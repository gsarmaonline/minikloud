package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"minikloud/internal/store"
)

const (
	sessionCookie = "minikloud_session"
	sessionTTL    = 7 * 24 * time.Hour
)

type ctxKey struct{}

// userView is the user as exposed over the API (never includes the hash).
type userView struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func toView(u store.User) userView { return userView{ID: u.ID, Username: u.Username} }

// dummyHash is compared against when the username does not exist, so a
// failed login takes the same time whether or not the user exists.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("minikloud-dummy"), bcrypt.DefaultCost)

// HashPassword returns a bcrypt hash of password.
func HashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(h), err
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "username and password are required")
		return
	}

	user, err := s.store.UserByUsername(r.Context(), req.Username)
	hash := []byte(user.PasswordHash)
	if errors.Is(err, store.ErrNotFound) {
		hash = dummyHash
	} else if err != nil {
		s.internalError(w, "load user", err)
		return
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(req.Password)) != nil || user.ID == 0 {
		s.logger.Warn("login failed", "username", req.Username, "remote", r.RemoteAddr)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		s.internalError(w, "generate session token", err)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(sessionTTL)
	if err := s.store.CreateSession(r.Context(), hashToken(token), user.ID, expires); err != nil {
		s.internalError(w, "create session", err)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, toView(user))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.store.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			s.internalError(w, "delete session", err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, toView(currentUser(r)))
}

// requireAuth rejects requests without a valid session and stores the user
// in the request context.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tok, ok := bearerToken(r); ok {
			user, err := s.store.APITokenUser(r.Context(), hashToken(tok))
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusUnauthorized, "invalid token")
				return
			}
			if err != nil {
				s.internalError(w, "load token", err)
				return
			}
			next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, user)))
			return
		}
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		user, err := s.store.SessionUser(r.Context(), hashToken(c.Value))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "not logged in")
			return
		}
		if err != nil {
			s.internalError(w, "load session", err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, user)))
	}
}

func currentUser(r *http.Request) store.User {
	u, _ := r.Context().Value(ctxKey{}).(store.User)
	return u
}

// requireJSON rejects POST requests that are not JSON. POST is the only
// state-changing method a cross-site HTML form can send; a cross-site
// application/json POST (and any DELETE/PUT/PATCH) needs a CORS preflight,
// which minikloud never grants. With SameSite=Lax cookies this blocks CSRF.
func requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) internalError(w http.ResponseWriter, op string, err error) {
	s.logger.Error(op, slog.Any("err", err))
	writeError(w, http.StatusInternalServerError, "internal error")
}

// EnsureAdmin creates the bootstrap admin user when the database has no
// users. It returns the generated password if one had to be generated.
func EnsureAdmin(ctx context.Context, st *store.Store, username, password string) (generated string, err error) {
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return "", err
	}
	if password == "" {
		raw := make([]byte, 18)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		password = base64.RawURLEncoding.EncodeToString(raw)
		generated = password
	}
	hash, err := HashPassword(password)
	if err != nil {
		return "", err
	}
	_, err = st.CreateUser(ctx, username, hash)
	return generated, err
}

// siteMayAsk lets the public website, and only the origin named in
// MINIKLOUD_SITE_ORIGIN, read the answer of a request with the visitor's
// cookie, so the site can show a Dashboard button to someone who is logged
// in. It gives that origin nothing else: no other route has these headers,
// and a browser sends the cookie only when the site and the app are the same
// site.
func (s *Server) siteMayAsk(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if o := s.cfg.SiteOrigin; o != "" && r.Header.Get("Origin") == o {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Vary", "Origin")
		}
		next(w, r)
	}
}

// loggedIn reports whether the request has a valid session.
func (s *Server) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	_, err = s.store.SessionUser(r.Context(), hashToken(c.Value))
	return err == nil
}

// siteHandler serves the public website under /about/. Its config.js is
// generated: the website is on the same address as the app, so the Login /
// Dashboard button needs no address and no cross-origin request.
func (s *Server) siteHandler(site fs.FS) http.Handler {
	files := http.StripPrefix("/about/", http.FileServerFS(site))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/about/config.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			io.WriteString(w, "window.MINIKLOUD = { appUrl: '' }\n")
			return
		}
		files.ServeHTTP(w, r)
	})
}

package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"minikloud/internal/store"
	"minikloud/internal/tfstate"
)

// The state endpoints are Terraform's "http" backend. They are guarded by the
// token of the state, sent as the basic-auth password, and not by a session.
// Terraform sends no cookie, and a token can be given to one pipeline and
// taken back without touching anyone's login.

// stateAuth checks the token of the state named in the path.
func (s *Server) stateAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, token, _ := r.BasicAuth()
		if !s.tfstate.Authorize(r.Context(), r.PathValue("name"), token) {
			w.Header().Set("WWW-Authenticate", `Basic realm="minikloud terraform state"`)
			writeError(w, http.StatusUnauthorized, "the token is wrong")
			return
		}
		next(w, r)
	}
}

// lockedAnswer is what Terraform shows when it is refused: the holder's own
// lock information.
func lockedAnswer(w http.ResponseWriter, held store.TFState) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusLocked)
	if held.LockInfo != "" {
		_, _ = io.WriteString(w, held.LockInfo)
		return
	}
	_, _ = io.WriteString(w, "{}")
}

func (s *Server) stateGet(w http.ResponseWriter, r *http.Request) {
	state, err := s.tfstate.Read(r.Context(), r.PathValue("name"))
	if err != nil {
		s.internalError(w, "read state", err)
		return
	}
	if state == nil {
		writeError(w, http.StatusNotFound, "no state yet")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(state)
}

func (s *Server) statePut(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, tfstate.MaxSize))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "the state is too large")
		return
	}
	// Terraform names the lock it holds in the ID parameter.
	_, err = s.tfstate.Write(r.Context(), r.PathValue("name"), r.URL.Query().Get("ID"), body)
	s.stateWritten(w, r, err, "write state")
}

func (s *Server) stateDelete(w http.ResponseWriter, r *http.Request) {
	err := s.tfstate.Clear(r.Context(), r.PathValue("name"), r.URL.Query().Get("ID"))
	s.stateWritten(w, r, err, "clear state")
}

func (s *Server) stateWritten(w http.ResponseWriter, r *http.Request, err error, op string) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, store.ErrLocked):
		held, _ := s.tfstate.Get(r.Context(), r.PathValue("name"))
		lockedAnswer(w, held)
	case errors.Is(err, store.ErrStaleState):
		writeError(w, http.StatusConflict, "this state is older than the one stored: run terraform again to fetch the latest")
	case errors.Is(err, tfstate.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.internalError(w, op, err)
	}
}

func (s *Server) stateLock(w http.ResponseWriter, r *http.Request) {
	info, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	held, err := s.tfstate.Lock(r.Context(), r.PathValue("name"), info)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, store.ErrLocked):
		lockedAnswer(w, held)
	case errors.Is(err, tfstate.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.internalError(w, "lock state", err)
	}
}

func (s *Server) stateUnlock(w http.ResponseWriter, r *http.Request) {
	info, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	held, err := s.tfstate.Unlock(r.Context(), r.PathValue("name"), info)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, store.ErrLocked):
		lockedAnswer(w, held)
	case errors.Is(err, tfstate.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.internalError(w, "unlock state", err)
	}
}

// What follows is for people, behind the session: creating states, handing
// out tokens, clearing a lock that was left behind, and going back.

type stateView struct {
	Name      string     `json:"name"`
	Version   int        `json:"version"`
	Serial    int64      `json:"serial"`
	HasState  bool       `json:"has_state"`
	Locked    bool       `json:"locked"`
	LockInfo  any        `json:"lock,omitempty"`
	LockedAt  *time.Time `json:"locked_at,omitempty"`
	Address   string     `json:"address"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	// Token is only in the answer that creates the state or replaces the token.
	Token string `json:"token,omitempty"`
	// Backend is the block to paste into Terraform's configuration.
	Backend string `json:"backend,omitempty"`
}

func (s *Server) stateAddress(r *http.Request, name string) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/api/tfstate/" + name
}

func (s *Server) toStateView(r *http.Request, t store.TFState) stateView {
	v := stateView{Name: t.Name, Version: t.Version, Serial: t.Serial, HasState: t.Version > 0, Locked: t.Locked(),
		Address: s.stateAddress(r, t.Name), CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
	if t.Locked() {
		var info any
		if json.Unmarshal([]byte(t.LockInfo), &info) == nil {
			v.LockInfo = info
		}
		at := t.LockedAt
		v.LockedAt = &at
	}
	return v
}

func backendBlock(address string) string {
	return "terraform {\n  backend \"http\" {\n    address        = \"" + address + "\"\n" +
		"    lock_address   = \"" + address + "/lock\"\n" +
		"    unlock_address = \"" + address + "/lock\"\n" +
		"    username       = \"minikloud\"\n" +
		"    # password: the token, from TF_HTTP_PASSWORD\n  }\n}\n"
}

func (s *Server) listStates(w http.ResponseWriter, r *http.Request) {
	states, err := s.tfstate.List(r.Context())
	if err != nil {
		s.internalError(w, "list states", err)
		return
	}
	out := make([]stateView, 0, len(states))
	for _, t := range states {
		out = append(out, s.toStateView(r, t))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	t, token, err := s.tfstate.Create(r.Context(), req.Name)
	switch {
	case errors.Is(err, tfstate.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "a state with this name exists")
		return
	case err != nil:
		s.internalError(w, "create state", err)
		return
	}
	v := s.toStateView(r, t)
	v.Token, v.Backend = token, backendBlock(v.Address)
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) stateName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if _, err := s.tfstate.Get(r.Context(), name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no such state")
		} else {
			s.internalError(w, "load state", err)
		}
		return "", false
	}
	return name, true
}

func (s *Server) rotateStateToken(w http.ResponseWriter, r *http.Request) {
	name, ok := s.stateName(w, r)
	if !ok {
		return
	}
	token, err := s.tfstate.RotateToken(r.Context(), name)
	if err != nil {
		s.internalError(w, "rotate token", err)
		return
	}
	t, _ := s.tfstate.Get(r.Context(), name)
	v := s.toStateView(r, t)
	v.Token, v.Backend = token, backendBlock(v.Address)
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) deleteState(w http.ResponseWriter, r *http.Request) {
	name, ok := s.stateName(w, r)
	if !ok {
		return
	}
	// The state says what exists at a provider. Deleting it makes Terraform
	// forget all of that, so it is not done while someone is working on it.
	if t, _ := s.tfstate.Get(r.Context(), name); t.Locked() {
		writeError(w, http.StatusConflict, "the state is locked: unlock it first")
		return
	}
	if err := s.tfstate.Delete(r.Context(), name); err != nil {
		s.internalError(w, "delete state", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// forceUnlock clears a lock a crashed run left behind.
func (s *Server) forceUnlockState(w http.ResponseWriter, r *http.Request) {
	name, ok := s.stateName(w, r)
	if !ok {
		return
	}
	if _, err := s.tfstate.Unlock(r.Context(), name, nil); err != nil {
		s.internalError(w, "unlock state", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stateVersions(w http.ResponseWriter, r *http.Request) {
	name, ok := s.stateName(w, r)
	if !ok {
		return
	}
	vs, err := s.tfstate.Versions(r.Context(), name)
	if err != nil {
		s.internalError(w, "list state versions", err)
		return
	}
	type version struct {
		Version   int       `json:"version"`
		Serial    int64     `json:"serial"`
		CreatedAt time.Time `json:"created_at"`
	}
	out := make([]version, 0, len(vs))
	for _, v := range vs {
		out = append(out, version{v.Version, v.Serial, v.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) restoreState(w http.ResponseWriter, r *http.Request) {
	name, ok := s.stateName(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("version"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid version")
		return
	}
	t, err := s.tfstate.Restore(r.Context(), name, n)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such version")
	case errors.Is(err, store.ErrLocked):
		writeError(w, http.StatusConflict, "the state is locked: unlock it first")
	case err != nil:
		s.internalError(w, "restore state", err)
	default:
		writeJSON(w, http.StatusOK, s.toStateView(r, t))
	}
}

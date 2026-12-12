package server

import (
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"minikloud/internal/cloud"
	"minikloud/internal/config"
	"minikloud/internal/deploy"
	"minikloud/internal/nodes"
	"minikloud/internal/platform"
	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

func newTestServer(t *testing.T, dist fstest.MapFS) (http.Handler, *store.Store) {
	t.Helper()
	return newTestServerWith(t, config.Config{}, dist)
}

func newTestServerWith(t *testing.T, cfg config.Config, dist fstest.MapFS) (http.Handler, *store.Store) {
	t.Helper()
	return newTestServerFull(t, cfg, dist, nil)
}

func newTestServerFull(t *testing.T, cfg config.Config, dist fstest.MapFS, site fs.FS) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir() // git sync keeps a working copy here
	}
	signer, err := nodes.LoadOrCreateKey(t.TempDir() + "/id_ed25519")
	if err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	nm := nodes.NewManager(st, signer, box, logger)
	h := New(cfg, st, nm, platform.NewEngine(st, nm, logger), deploy.NewEngine(st, nm, box, logger), box, cloud.NewProvisioner(st, nm, box), dist, site, logger)
	return h, st
}

func TestNodeViewWarnsOnLowDisk(t *testing.T) {
	low := toNodeView(store.Node{Facts: store.NodeFacts{DiskTotalMB: 19 * 1024, DiskFreeMB: 9 * 1024}})
	if len(low.Warnings) != 1 || !strings.Contains(low.Warnings[0], "Only 9 GB of disk is free (of 19 GB)") {
		t.Fatalf("warnings: %v", low.Warnings)
	}
	for name, n := range map[string]store.Node{
		"unread": {},
		"roomy":  {Facts: store.NodeFacts{DiskTotalMB: 200 * 1024, DiskFreeMB: 150 * 1024}},
	} {
		if v := toNodeView(n); v.Warnings == nil || len(v.Warnings) != 0 {
			t.Fatalf("%s: warnings %v, want an empty list", name, v.Warnings)
		}
	}
}

func do(h http.Handler, method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sessionFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func TestHealth(t *testing.T) {
	h, _ := newTestServer(t, fstest.MapFS{})
	rec := do(h, http.MethodGet, "/api/health", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestUnknownAPIRouteIsJSON404(t *testing.T) {
	h, _ := newTestServer(t, fstest.MapFS{})
	rec := do(h, http.MethodGet, "/api/nope", "")
	if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestLoginFlow(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{})
	if _, err := EnsureAdmin(context.Background(), st, "admin", "s3cret-pass"); err != nil {
		t.Fatal(err)
	}

	if rec := do(h, http.MethodGet, "/api/auth/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without session: got %d", rec.Code)
	}

	for _, body := range []string{
		`{"username":"admin","password":"wrong"}`,
		`{"username":"nobody","password":"s3cret-pass"}`,
		`{"username":"","password":""}`,
	} {
		if rec := do(h, http.MethodPost, "/api/auth/login", body); rec.Code < 400 {
			t.Fatalf("login %s: got %d", body, rec.Code)
		}
	}

	rec := do(h, http.MethodPost, "/api/auth/login", `{"username":"Admin","password":"s3cret-pass"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: got %d %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "hash") {
		t.Fatalf("login response leaks hash: %q", rec.Body.String())
	}
	cookie := sessionFrom(t, rec)
	if !cookie.HttpOnly {
		t.Fatal("session cookie is not HttpOnly")
	}

	rec = do(h, http.MethodGet, "/api/auth/me", "", cookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"admin"`) {
		t.Fatalf("me: got %d %q", rec.Code, rec.Body.String())
	}

	if rec := do(h, http.MethodPost, "/api/auth/logout", "{}", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: got %d", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/api/auth/me", "", cookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout: got %d", rec.Code)
	}
}

func TestLoginRequiresJSONContentType(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{})
	if _, err := EnsureAdmin(context.Background(), st, "admin", "s3cret-pass"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"s3cret-pass"}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestEnsureAdminGeneratesPasswordOnce(t *testing.T) {
	_, st := newTestServer(t, fstest.MapFS{})
	ctx := context.Background()
	pw, err := EnsureAdmin(ctx, st, "admin", "")
	if err != nil || len(pw) < 20 {
		t.Fatalf("first: pw=%q err=%v", pw, err)
	}
	pw, err = EnsureAdmin(ctx, st, "admin", "")
	if err != nil || pw != "" {
		t.Fatalf("second: pw=%q err=%v", pw, err)
	}
}

func TestSPA(t *testing.T) {
	h, _ := newTestServer(t, fstest.MapFS{
		"index.html":    {Data: []byte("<html>app</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	})
	if rec := do(h, http.MethodGet, "/assets/app.js", ""); !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("asset: got %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(h, http.MethodGet, "/dashboard", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("fallback: got %d %q", rec.Code, rec.Body.String())
	}
}

func TestSPANotBuilt(t *testing.T) {
	h, _ := newTestServer(t, fstest.MapFS{})
	if rec := do(h, http.MethodGet, "/", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d", rec.Code)
	}
}

func login(t *testing.T, h http.Handler, st *store.Store) *http.Cookie {
	t.Helper()
	if _, err := EnsureAdmin(context.Background(), st, "admin", "s3cret-pass"); err != nil {
		t.Fatal(err)
	}
	return sessionFrom(t, do(h, http.MethodPost, "/api/auth/login", `{"username":"admin","password":"s3cret-pass"}`))
}

func TestNodesRequireAuth(t *testing.T) {
	h, _ := newTestServer(t, fstest.MapFS{})
	for _, path := range []string{"/api/nodes", "/api/ssh-key", "/api/nodes/1"} {
		if rec := do(h, http.MethodGet, path, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: got %d", path, rec.Code)
		}
	}
}

func TestNodeCRUD(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{})
	c := login(t, h, st)

	rec := do(h, http.MethodGet, "/api/ssh-key", "", c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ssh-ed25519 ") {
		t.Fatalf("ssh-key: %d %q", rec.Code, rec.Body.String())
	}

	for _, body := range []string{
		`{"name":"Bad Name","host":"10.0.0.1","username":"root"}`,
		`{"name":"ok","host":"","username":"root"}`,
		`{"name":"ok","host":"10.0.0.1","username":""}`,
		`{"name":"ok","host":"10.0.0.1","username":"root","port":70000}`,
	} {
		if rec := do(h, http.MethodPost, "/api/nodes", body, c); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d", body, rec.Code)
		}
	}

	// Port 1 on localhost refuses quickly, so the node is created offline.
	rec = do(h, http.MethodPost, "/api/nodes", `{"name":"web-1","host":"127.0.0.1","port":1,"username":"root"}`, c)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"status":"offline"`) {
		t.Fatalf("create: %d %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("response mentions password: %q", rec.Body.String())
	}
	if rec := do(h, http.MethodPost, "/api/nodes", `{"name":"web-1","host":"127.0.0.1","port":1,"username":"root"}`, c); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate: got %d", rec.Code)
	}

	rec = do(h, http.MethodGet, "/api/nodes", "", c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"web-1"`) {
		t.Fatalf("list: %d %q", rec.Code, rec.Body.String())
	}

	if rec := do(h, http.MethodDelete, "/api/nodes/1", "", c); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: got %d", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/api/nodes/1", "", c); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: got %d", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/api/nodes", "", c); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("list after delete: %q", rec.Body.String())
	}
}

func TestNodeAuthValidationAndSecrecy(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{})
	c := login(t, h, st)

	for body, want := range map[string]string{
		`{"name":"a","host":"127.0.0.1","port":1,"username":"u","auth_method":"password"}`:                                     "password is required",
		`{"name":"a","host":"127.0.0.1","port":1,"username":"u","auth_method":"private_key"}`:                                  "private key is required",
		`{"name":"a","host":"127.0.0.1","port":1,"username":"u","auth_method":"private_key","private_key":"ssh-ed25519 AAAA"}`: "public key",
		`{"name":"a","host":"127.0.0.1","port":1,"username":"u","auth_method":"private_key","private_key":"garbage"}`:          "invalid private key",
		`{"name":"a","host":"127.0.0.1","port":1,"username":"u","auth_method":"telepathy"}`:                                    "unknown auth method",
	} {
		rec := do(h, http.MethodPost, "/api/nodes", body, c)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: got %d %q, want %q", body, rec.Code, rec.Body.String(), want)
		}
	}

	rec := do(h, http.MethodPost, "/api/nodes",
		`{"name":"pw-node","host":"127.0.0.1","port":1,"username":"ubuntu","auth_method":"password","password":"Sup3r-Secret!"}`, c)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"auth_method":"password"`) {
		t.Fatalf("create: %d %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Sup3r-Secret!") {
		t.Fatal("password returned by the API")
	}
	nodes, _ := st.ListNodes(context.Background())
	if len(nodes) != 1 || len(nodes[0].AuthSecret) == 0 || strings.Contains(string(nodes[0].AuthSecret), "Sup3r") {
		t.Fatalf("secret not sealed at rest: %q", nodes[0].AuthSecret)
	}

	// Switch back to the minikloud key: the stored secret is dropped.
	rec = do(h, http.MethodPut, "/api/nodes/1/auth", `{"username":"root","auth_method":"minikloud_key"}`, c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auth_method":"minikloud_key"`) ||
		!strings.Contains(rec.Body.String(), `"username":"root"`) {
		t.Fatalf("set auth: %d %q", rec.Code, rec.Body.String())
	}
	n, _ := st.Node(context.Background(), 1)
	if n.AuthSecret != nil {
		t.Fatal("secret kept after switching to the minikloud key")
	}
}

func TestSiteMayAskIfLoggedIn(t *testing.T) {
	h, st := newTestServerWith(t, config.Config{SiteOrigin: "https://minikloud.example.com"}, nil)
	cookie := login(t, h, st)
	ask := func(path, origin string, session bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if session {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	const site = "https://minikloud.example.com"
	// The site hears the answer, whether it is yes or no.
	for session, want := range map[bool]int{true: 200, false: 401} {
		rec := ask("/api/auth/me", site, session)
		if rec.Code != want || rec.Header().Get("Access-Control-Allow-Origin") != site || rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Errorf("session=%v: %d %v", session, rec.Code, rec.Header())
		}
	}
	// Nobody else does, and no other route is opened to the site.
	for _, tc := range []struct{ path, origin string }{
		{"/api/auth/me", "https://evil.example.com"},
		{"/api/auth/me", "https://minikloud.example.com.evil.com"},
		{"/api/auth/me", ""},
		{"/api/nodes", site},
	} {
		if v := ask(tc.path, tc.origin, true).Header().Get("Access-Control-Allow-Origin"); v != "" {
			t.Errorf("%s from %q was allowed: %q", tc.path, tc.origin, v)
		}
	}
	// With no site configured, nothing is allowed.
	h2, st2 := newTestServer(t, nil)
	req := httptest.NewRequest("GET", "/api/auth/me", nil)
	req.Header.Set("Origin", site)
	req.AddCookie(login(t, h2, st2))
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("an origin was allowed with no site configured")
	}
}

func TestWebsiteInTheBinary(t *testing.T) {
	dist := fstest.MapFS{"index.html": {Data: []byte("<html>dashboard</html>")}, "assets/app.js": {Data: []byte("app")}}
	site := fstest.MapFS{
		"index.html": {Data: []byte("<html>landing</html>")},
		"style.css":  {Data: []byte("body{}")},
		"config.js":  {Data: []byte("window.MINIKLOUD = { appUrl: 'http://elsewhere' }")},
	}
	h, st := newTestServerFull(t, config.Config{}, dist, site)
	cookie := login(t, h, st)

	// Not logged in, the root is the website.
	rec := do(h, "GET", "/", "")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/about/" {
		t.Fatalf("/ logged out: %d %v", rec.Code, rec.Header())
	}
	if rec := do(h, "GET", "/about/", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "landing") {
		t.Fatalf("/about/: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/about", ""); rec.Code/100 != 3 || rec.Header().Get("Location") != "/about/" {
		t.Fatalf("/about: %d %v", rec.Code, rec.Header())
	}
	if rec := do(h, "GET", "/about/style.css", ""); rec.Code != http.StatusOK || rec.Body.String() != "body{}" {
		t.Fatalf("style: %d %q", rec.Code, rec.Body)
	}
	// The page talks to its own app, whatever config.js a standalone copy has.
	if rec := do(h, "GET", "/about/config.js", ""); !strings.Contains(rec.Body.String(), "appUrl: ''") || strings.Contains(rec.Body.String(), "elsewhere") {
		t.Fatalf("config.js: %s", rec.Body)
	}

	// Logged in, the root is the dashboard, and the website is still there.
	if rec := do(h, "GET", "/", "", cookie); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "dashboard") {
		t.Fatalf("/ logged in: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/about/", "", cookie); !strings.Contains(rec.Body.String(), "landing") {
		t.Fatalf("/about/ logged in: %s", rec.Body)
	}
	// A deep link still goes to the app, which sends a visitor to /login.
	if rec := do(h, "GET", "/apps/3", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "dashboard") {
		t.Fatalf("deep link: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/login", ""); !strings.Contains(rec.Body.String(), "dashboard") {
		t.Fatalf("/login: %s", rec.Body)
	}
	if rec := do(h, "POST", "/about/", "{}", cookie); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /about/: %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/health", ""); rec.Code != http.StatusOK {
		t.Fatalf("api: %d", rec.Code)
	}
}

func TestStaticFilesAreCompressedAndCached(t *testing.T) {
	js := strings.Repeat("console.log('hello');\n", 500)
	h, _ := newTestServer(t, fstest.MapFS{
		"index.html":      {Data: []byte("<html></html>")},
		"assets/app-1.js": {Data: []byte(js)},
	})
	req := httptest.NewRequest(http.MethodGet, "/assets/app-1.js", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Body.Len() >= len(js)/4 {
		t.Fatalf("not compressed: %q, %d of %d bytes", rec.Header().Get("Content-Encoding"), rec.Body.Len(), len(js))
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("a hashed asset is not cached for good: %q", cc)
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(zr); string(got) != js {
		t.Fatal("the compressed file does not decompress to the original")
	}

	// Without gzip the file comes as it is; the page itself is never cached.
	plain := httptest.NewRecorder()
	h.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, "/assets/app-1.js", nil))
	if plain.Header().Get("Content-Encoding") != "" || plain.Body.String() != js {
		t.Fatal("a browser without gzip got compressed data")
	}
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/apps/3", nil))
	if page.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(page.Body.String(), "<html>") {
		t.Fatalf("a client-side route: %q %q", page.Header().Get("Cache-Control"), page.Body)
	}
}

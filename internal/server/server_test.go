package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"minikloud/internal/config"
)

func newTestServer(dist fstest.MapFS) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(config.Config{Mode: "test"}, dist, logger)
}

func do(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

var builtDist = fstest.MapFS{
	"index.html":    {Data: []byte("<html>app</html>")},
	"assets/app.js": {Data: []byte("console.log(1)")},
}

func TestHealth(t *testing.T) {
	rec := do(newTestServer(builtDist), http.MethodGet, "/api/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["status"] != "ok" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestResourceTypes(t *testing.T) {
	rec := do(newTestServer(builtDist), http.MethodGet, "/api/resource-types")
	var types []ResourceType
	if err := json.Unmarshal(rec.Body.Bytes(), &types); err != nil {
		t.Fatal(err)
	}
	if len(types) == 0 {
		t.Fatal("expected resource types")
	}
}

func TestUnknownAPIRouteIsJSON404(t *testing.T) {
	rec := do(newTestServer(builtDist), http.MethodGet, "/api/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestSPA(t *testing.T) {
	h := newTestServer(builtDist)
	cases := []struct {
		path, want string
	}{
		{"/", "<html>app</html>"},
		{"/canvas/123", "<html>app</html>"},
		{"/assets/app.js", "console.log(1)"},
	}
	for _, tc := range cases {
		rec := do(h, http.MethodGet, tc.path)
		if rec.Code != http.StatusOK || rec.Body.String() != tc.want {
			t.Errorf("%s: status=%d body=%q", tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestSPANotBuilt(t *testing.T) {
	rec := do(newTestServer(fstest.MapFS{}), http.MethodGet, "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

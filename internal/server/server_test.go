package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"minikloud/internal/config"
	"minikloud/internal/inventory"
	"minikloud/internal/scan"
	"minikloud/internal/store"
)

func newTestServer(t *testing.T, dist fstest.MapFS) http.Handler {
	h, _ := newTestServerWithStore(t, dist)
	return h
}

func newTestServerWithStore(t *testing.T, dist fstest.MapFS) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	scans := scan.New(st, nil, logger, 0)
	t.Cleanup(func() { scans.Stop(); st.Close() })
	return New(config.Config{Mode: "test"}, Deps{Store: st, Scans: scans}, dist, logger), st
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
	rec := do(newTestServer(t, builtDist), http.MethodGet, "/api/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["status"] != "ok" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestResourceTypes(t *testing.T) {
	rec := do(newTestServer(t, builtDist), http.MethodGet, "/api/resource-types")
	var types []ResourceType
	if err := json.Unmarshal(rec.Body.Bytes(), &types); err != nil {
		t.Fatal(err)
	}
	if len(types) == 0 {
		t.Fatal("expected resource types")
	}
}

func TestUnknownAPIRouteIsJSON404(t *testing.T) {
	rec := do(newTestServer(t, builtDist), http.MethodGet, "/api/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestSPA(t *testing.T) {
	h := newTestServer(t, builtDist)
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
	rec := do(newTestServer(t, fstest.MapFS{}), http.MethodGet, "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestInventoryEndpoints(t *testing.T) {
	h, st := newTestServerWithStore(t, builtDist)
	ctx := t.Context()
	sc, _ := st.CreateScan(ctx, "manual", time.Now())
	arn := "arn:aws:ec2:us-east-1:1:vpc/vpc-1"
	if err := st.SaveResult(ctx, sc.ID, inventory.ScanResult{
		AccountID: "1",
		Resources: []inventory.Resource{
			{ARN: arn, AccountID: "1", Region: "us-east-1", Service: "ec2", Type: inventory.TypeVPC,
				ResourceID: "vpc-1", Name: "main", Collector: "ec2", CollectorRegion: "us-east-1"},
		},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	var list struct {
		Items []inventory.Resource `json:"items"`
		Total int                  `json:"total"`
	}
	rec := do(h, http.MethodGet, "/api/resources?region=us-east-1,eu-west-1&type=ec2:vpc")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || list.Total != 1 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}

	rec = do(h, http.MethodGet, "/api/resources/detail?arn="+url.QueryEscape(arn))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"related":[]`) {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	if rec = do(h, http.MethodGet, "/api/resources/detail?arn=nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing detail: %d", rec.Code)
	}

	for _, path := range []string{"/api/inventory/stats", "/api/inventory/graph?region=us-east-1", "/api/scans", "/api/scans/1"} {
		if rec = do(h, http.MethodGet, path); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if rec = do(h, http.MethodGet, "/api/scans/999"); rec.Code != http.StatusNotFound {
		t.Errorf("missing scan: %d", rec.Code)
	}
}

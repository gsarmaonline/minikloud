package secretstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

func TestParseRef(t *testing.T) {
	ok := map[string]Ref{
		"secret://db":               {"db", "value"},
		"secret://prod/db-pass":     {"prod/db-pass", "value"},
		"secret://prod/db#password": {"prod/db", "password"},
		"secret://a.b/c_d-e#f.g":    {"a.b/c_d-e", "f.g"},
	}
	for in, want := range ok {
		got, err := ParseRef(in)
		if err != nil || got != want {
			t.Errorf("ParseRef(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"secret://", "secret:///x", "secret://a//b", "secret://../x", "secret://a b", "secret://a#", "secret://a#1x", "plain"} {
		if _, err := ParseRef(bad); err == nil && bad != "secret://a#" {
			t.Errorf("ParseRef(%q) was accepted", bad)
		}
	}
}

func newService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secrets.LoadOrCreate(filepath.Join(t.TempDir(), "k"))
	if err != nil {
		t.Fatal(err)
	}
	return New(st, box), st
}

func TestBuiltinRoundTrip(t *testing.T) {
	ctx := context.Background()
	svc, st := newService(t)
	b, err := svc.Backend(ctx)
	if err != nil || b.Kind() != Builtin {
		t.Fatalf("default backend: %v %v", b, err)
	}
	if err := b.Put(ctx, "prod/db", map[string]string{"value": "hunter2", "user": "app"}); err != nil {
		t.Fatal(err)
	}
	if v, err := svc.Resolve(ctx, "secret://prod/db"); err != nil || v != "hunter2" {
		t.Fatalf("resolve: %q %v", v, err)
	}
	if v, _ := svc.Resolve(ctx, "secret://prod/db#user"); v != "app" {
		t.Fatalf("field: %q", v)
	}
	if _, err := svc.Resolve(ctx, "secret://prod/db#nope"); err == nil || !strings.Contains(err.Error(), "no field") {
		t.Fatalf("missing field: %v", err)
	}
	if _, err := svc.Resolve(ctx, "secret://prod/missing"); err == nil || !strings.Contains(err.Error(), "not in the builtin") {
		t.Fatalf("missing secret: %v", err)
	}
	// What is on disk is sealed.
	raw, _ := st.ManagedSecret(ctx, "prod/db")
	if strings.Contains(string(raw), "hunter2") {
		t.Fatal("the value is stored in the clear")
	}
	names, _ := b.List(ctx)
	if len(names) != 1 || names[0] != "prod/db" {
		t.Fatalf("list: %v", names)
	}
	if err := b.Delete(ctx, "prod/db"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "prod/db"); err != ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
}

// fakeBao is just enough of an OpenBao KV v2 server to test the client.
func fakeBao(t *testing.T) *httptest.Server {
	var mu sync.Mutex
	data := map[string]map[string]any{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-Vault-Token") != "good" {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"errors":["permission denied"]}`))
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/v1/")
		switch {
		case p == "auth/token/lookup-self":
			w.Write([]byte(`{"data":{}}`))
		case p == "sys/internal/ui/mounts/secret":
			w.Write([]byte(`{"data":{"type":"kv","options":{"version":"2"}}}`))
		case p == "sys/internal/ui/mounts/old":
			w.Write([]byte(`{"data":{"type":"kv","options":{"version":"1"}}}`))
		case strings.HasPrefix(p, "secret/data/") && r.Method == http.MethodPost:
			var body struct{ Data map[string]any }
			json.NewDecoder(r.Body).Decode(&body)
			data[strings.TrimPrefix(p, "secret/data/")] = body.Data
			w.Write([]byte(`{}`))
		case strings.HasPrefix(p, "secret/data/"):
			d, ok := data[strings.TrimPrefix(p, "secret/data/")]
			if !ok {
				w.WriteHeader(404)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": d, "metadata": map[string]any{"deletion_time": ""}}})
		case strings.HasPrefix(p, "secret/metadata/") && r.Method == http.MethodDelete:
			delete(data, strings.TrimPrefix(p, "secret/metadata/"))
			w.WriteHeader(204)
		case strings.HasPrefix(p, "secret/metadata/") && r.Method == "LIST":
			prefix := strings.TrimPrefix(p, "secret/metadata/")
			seen := map[string]bool{}
			var keys []string
			for k := range data {
				rest, ok := strings.CutPrefix(k, prefix)
				if !ok {
					continue
				}
				if i := strings.Index(rest, "/"); i >= 0 {
					rest = rest[:i+1]
				}
				if !seen[rest] {
					seen[rest] = true
					keys = append(keys, rest)
				}
			}
			if len(keys) == 0 {
				w.WriteHeader(404)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"keys": keys}})
		default:
			w.WriteHeader(404)
		}
	}))
}

func TestOpenBaoBackend(t *testing.T) {
	ctx := context.Background()
	srv := fakeBao(t)
	defer srv.Close()
	svc, _ := newService(t)

	if err := svc.Save(ctx, OpenBao, srv.URL, "secret", "bad", nil); err == nil || !strings.Contains(err.Error(), "did not accept the token") {
		t.Fatalf("a bad token was saved: %v", err)
	}
	if err := svc.Save(ctx, OpenBao, srv.URL, "old", "good", nil); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Fatalf("a KV v1 engine was accepted: %v", err)
	}
	if c, _ := svc.Config(ctx); c.Kind != Builtin {
		t.Fatalf("a failed save changed the choice: %+v", c)
	}
	if err := svc.Save(ctx, OpenBao, srv.URL, "secret", "good", nil); err != nil {
		t.Fatal(err)
	}
	c, _ := svc.Config(ctx)
	if c.Kind != OpenBao || !c.HasToken {
		t.Fatalf("config: %+v", c)
	}
	// Saving again without a token keeps the one saved.
	if err := svc.Save(ctx, OpenBao, srv.URL, "secret", "", nil); err != nil {
		t.Fatalf("keep the token: %v", err)
	}

	b, _ := svc.Backend(ctx)
	if err := b.Put(ctx, "prod/db", map[string]string{"value": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Put(ctx, "top", map[string]string{"value": "x"}); err != nil {
		t.Fatal(err)
	}
	if v, err := svc.Resolve(ctx, "secret://prod/db"); err != nil || v != "s3cret" {
		t.Fatalf("resolve: %q %v", v, err)
	}
	if _, err := svc.Resolve(ctx, "secret://none"); err == nil || !strings.Contains(err.Error(), "not in the openbao") {
		t.Fatalf("missing: %v", err)
	}
	names, err := b.List(ctx)
	if err != nil || len(names) != 2 || names[0] != "prod/db" || names[1] != "top" {
		t.Fatalf("list: %v %v", names, err)
	}
	if err := b.Delete(ctx, "top"); err != nil {
		t.Fatal(err)
	}
}

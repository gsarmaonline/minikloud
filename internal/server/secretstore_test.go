package server

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSecretsAreWriteOnly(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{})
	if rec := do(h, http.MethodGet, "/api/secrets", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("secrets without a login: %d", rec.Code)
	}
	c := login(t, h, st)

	if rec := do(h, http.MethodGet, "/api/secret-store", "", c); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"kind":"builtin"`) {
		t.Fatalf("the default store: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPut, "/api/secrets/prod/db-password", `{"value":"hunter2"}`, c); rec.Code != http.StatusNoContent {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, http.MethodGet, "/api/secrets", "", c)
	if !strings.Contains(rec.Body.String(), `"prod/db-password"`) || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("list shows the name and never the value: %s", rec.Body)
	}
	for _, bad := range []string{"/api/secrets/a//b", "/api/secrets/..%2fx"} {
		if rec := do(h, http.MethodPut, bad, `{"value":"x"}`, c); rec.Code/100 == 2 {
			t.Errorf("%s was accepted: %d", bad, rec.Code)
		}
	}
	if rec := do(h, http.MethodPut, "/api/secrets/empty", `{}`, c); rec.Code != http.StatusBadRequest {
		t.Fatalf("an empty secret: %d", rec.Code)
	}
	if rec := do(h, http.MethodDelete, "/api/secrets/prod/db-password", "", c); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := do(h, http.MethodDelete, "/api/secrets/prod/db-password", "", c); rec.Code != http.StatusNotFound {
		t.Fatalf("delete twice: %d", rec.Code)
	}
}

func TestSecretStoreIsTriedBeforeItIsSaved(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{})
	c := login(t, h, st)
	rec := do(h, http.MethodPut, "/api/secret-store", `{"kind":"openbao","address":"not a url","token":"x"}`, c)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "OpenBao address") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPut, "/api/secret-store", `{"kind":"vault9"}`, c); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown kind: %d", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/api/secret-store", "", c); !strings.Contains(rec.Body.String(), `"kind":"builtin"`) {
		t.Fatalf("a refused choice changed the store: %s", rec.Body)
	}
}

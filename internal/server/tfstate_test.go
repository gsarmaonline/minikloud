package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// state sends a request to Terraform's http backend with a token.
func state(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.SetBasicAuth("minikloud", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func tfJSON(serial int, lineage string) string {
	b, _ := json.Marshal(map[string]any{"version": 4, "terraform_version": "1.9.0", "serial": serial, "lineage": lineage,
		"outputs": map[string]any{}, "resources": []any{}})
	return string(b)
}

func TestTerraformStateBackend(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)

	rec := do(h, "POST", "/api/tfstates", `{"name":"Bad Name"}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad name: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", "/api/tfstates", `{"name":"prod"}`, cookie)
	var created stateView
	json.Unmarshal(rec.Body.Bytes(), &created)
	if rec.Code != http.StatusCreated || !strings.HasPrefix(created.Token, "mk_") || !strings.Contains(created.Backend, `backend "http"`) ||
		!strings.HasSuffix(created.Address, "/api/tfstate/prod") {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", "/api/tfstates", `{"name":"prod"}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d", rec.Code)
	}
	tok, path := created.Token, "/api/tfstate/prod"

	// The token is the only way in: not a session, not another state's token.
	for name, req := range map[string]*httptest.ResponseRecorder{
		"no token":    state(h, "GET", path, "", ""),
		"wrong token": state(h, "GET", path, "", "mk_nope"),
		"unknown":     state(h, "GET", "/api/tfstate/other", "", tok),
	} {
		if req.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, req.Code)
		}
	}
	if rec := do(h, "GET", path, "", cookie); rec.Code != http.StatusUnauthorized {
		t.Errorf("a session opened a state: %d", rec.Code)
	}

	// Nothing written yet.
	if rec := state(h, "GET", path, "", tok); rec.Code != http.StatusNotFound {
		t.Fatalf("empty state: %d", rec.Code)
	}

	// Terraform locks, writes with the lock's ID, unlocks.
	lock := `{"ID":"abc","Operation":"OperationTypeApply","Who":"me@laptop","Created":"2026-01-01T00:00:00Z"}`
	if rec := state(h, "LOCK", path+"/lock", lock, tok); rec.Code != http.StatusOK {
		t.Fatalf("lock: %d %s", rec.Code, rec.Body)
	}
	// A second locker is refused and sees who holds it.
	rec = state(h, "LOCK", path+"/lock", `{"ID":"zzz","Who":"ci"}`, tok)
	if rec.Code != http.StatusLocked || !strings.Contains(rec.Body.String(), "me@laptop") {
		t.Fatalf("second lock: %d %s", rec.Code, rec.Body)
	}
	// Nobody writes without the lock's ID while it is held.
	if rec := state(h, "POST", path, tfJSON(1, "L"), tok); rec.Code != http.StatusLocked {
		t.Fatalf("write without the lock: %d", rec.Code)
	}
	if rec := state(h, "POST", path+"?ID=zzz", tfJSON(1, "L"), tok); rec.Code != http.StatusLocked {
		t.Fatalf("write with another lock: %d", rec.Code)
	}
	if rec := state(h, "POST", path+"?ID=abc", `not json`, tok); rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage: %d", rec.Code)
	}
	if rec := state(h, "POST", path+"?ID=abc", tfJSON(1, "L"), tok); rec.Code != http.StatusOK {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	// Someone else's unlock does not release it; the holder's does.
	if rec := state(h, "UNLOCK", path+"/lock", `{"ID":"zzz"}`, tok); rec.Code != http.StatusLocked {
		t.Fatalf("unlock by another: %d", rec.Code)
	}
	if rec := state(h, "UNLOCK", path+"/lock", `{"ID":"abc"}`, tok); rec.Code != http.StatusOK {
		t.Fatalf("unlock: %d", rec.Code)
	}

	rec = state(h, "GET", path, "", tok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"serial":1`) {
		t.Fatalf("read: %d %s", rec.Code, rec.Body)
	}

	// A write that would go back in time is refused; going forward is not.
	if rec := state(h, "POST", path, tfJSON(2, "L"), tok); rec.Code != http.StatusOK {
		t.Fatalf("serial 2: %d", rec.Code)
	}
	if rec := state(h, "POST", path, tfJSON(1, "L"), tok); rec.Code != http.StatusConflict {
		t.Fatalf("an older serial: %d %s", rec.Code, rec.Body)
	}

	// The list tells people, and never the token or the state.
	rec = do(h, "GET", "/api/tfstates", "", cookie)
	var list []stateView
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 1 || list[0].Serial != 2 || list[0].Version != 2 || !list[0].HasState || list[0].Locked || list[0].Token != "" ||
		strings.Contains(rec.Body.String(), "mk_") {
		t.Fatalf("list: %s", rec.Body)
	}

	// Versions are kept, and an older one can be brought back.
	rec = do(h, "GET", "/api/tfstates/prod/versions", "", cookie)
	if !strings.Contains(rec.Body.String(), `"version":1`) || !strings.Contains(rec.Body.String(), `"version":2`) {
		t.Fatalf("versions: %s", rec.Body)
	}
	if rec := do(h, "POST", "/api/tfstates/prod/versions/1/restore", `{}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if rec := state(h, "GET", path, "", tok); !strings.Contains(rec.Body.String(), `"serial":1`) {
		t.Fatalf("after restore: %s", rec.Body)
	}
	if rec := do(h, "POST", "/api/tfstates/prod/versions/99/restore", `{}`, cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("restore a missing version: %d", rec.Code)
	}

	// A lock left behind is cleared by a person, and not by deleting the state.
	state(h, "LOCK", path+"/lock", lock, tok)
	if rec := do(h, "DELETE", "/api/tfstates/prod", "", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("delete a locked state: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/tfstates/prod/versions/2/restore", `{}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("restore into a lock: %d", rec.Code)
	}
	if rec := do(h, "DELETE", "/api/tfstates/prod/lock", "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("force unlock: %d", rec.Code)
	}

	// A new token stops the old one.
	rec = do(h, "POST", "/api/tfstates/prod/token", `{}`, cookie)
	var rotated stateView
	json.Unmarshal(rec.Body.Bytes(), &rotated)
	if rec.Code != http.StatusOK || rotated.Token == "" || rotated.Token == tok {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	if rec := state(h, "GET", path, "", tok); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the old token: %d", rec.Code)
	}
	if rec := state(h, "GET", path, "", rotated.Token); rec.Code != http.StatusOK {
		t.Fatalf("the new token: %d", rec.Code)
	}

	// Terraform's delete empties the state; the management delete removes it.
	if rec := state(h, "DELETE", path, "", rotated.Token); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d", rec.Code)
	}
	if rec := state(h, "GET", path, "", rotated.Token); rec.Code != http.StatusNotFound {
		t.Fatalf("read after clear: %d", rec.Code)
	}
	if rec := do(h, "DELETE", "/api/tfstates/prod", "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := state(h, "GET", path, "", rotated.Token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a deleted state: %d", rec.Code)
	}
}

func TestTerraformStateIsSealedAtRest(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	var created stateView
	json.Unmarshal(do(h, "POST", "/api/tfstates", `{"name":"prod"}`, cookie).Body.Bytes(), &created)
	body := strings.Replace(tfJSON(1, "L"), `"resources":[]`, `"resources":[{"secret":"hunter2-in-state"}]`, 1)
	if rec := state(h, "POST", "/api/tfstate/prod", body, created.Token); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body)
	}
	_, sealed, err := st.TFStateContent(t.Context(), "prod")
	if err != nil || len(sealed) == 0 || strings.Contains(string(sealed), "hunter2") {
		t.Fatalf("stored in the clear: %v %q", err, sealed)
	}
}

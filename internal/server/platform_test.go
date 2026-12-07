package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestPlatformAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)

	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cluster: %d %s", rec.Code, rec.Body)
	}
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)
	base := fmt.Sprintf("/api/clusters/%d/platform", c.ID)

	var v platformView
	rec = do(h, "GET", base, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Ready || v.Applied != "" || v.LastJob != nil || len(v.Components) != 8 || v.Changes != 5 {
		t.Fatalf("new cluster: %+v", v)
	}

	rec = do(h, "PUT", base+"/addons", `{"addons":["grafana","victoria-metrics"]}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("addons: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Changes != 7 {
		t.Fatalf("with two add-ons: %d changes", v.Changes)
	}
	for _, body := range []string{`{"addons":["argo-cd"]}`, `{"addons":["nope"]}`} {
		if rec := do(h, "PUT", base+"/addons", body, cookie); rec.Code != http.StatusConflict {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	// No k3s server yet.
	if rec := do(h, "POST", base+"/apply", `{}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("apply without a server: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/api/clusters/999/platform", "", cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown cluster: %d", rec.Code)
	}
	if rec := do(h, "GET", base, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rec.Code)
	}
}

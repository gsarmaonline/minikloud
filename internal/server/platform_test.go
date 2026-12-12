package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"minikloud/internal/deploy"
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
	if v.Ready || v.Applied != "" || v.LastJob != nil || len(v.Components) != 10 || v.Changes != 6 {
		t.Fatalf("new cluster: %+v", v)
	}

	rec = do(h, "PUT", base+"/addons", `{"addons":["grafana","victoria-metrics"]}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("addons: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Changes != 8 {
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

func TestTLSSettingAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)
	base := fmt.Sprintf("/api/clusters/%d", c.ID)

	for _, bad := range []string{`{"email":"nope"}`, `{"email":"a@b"}`, `{"email":"x@example.com\nkind: Secret"}`, `{"email":"a b@example.com"}`} {
		if rec := do(h, "PUT", base+"/tls", bad, cookie); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	rec = do(h, "PUT", base+"/tls", `{"email":" ops@example.com ","staging":true}`, cookie)
	var v platformView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Code != http.StatusOK || v.ACMEEmail != "ops@example.com" || !v.ACMEStaging || v.Changes != 7 {
		t.Fatalf("set: %d changes=%d %s", rec.Code, v.Changes, rec.Body)
	}
	var issuer *componentView
	for i := range v.Components {
		if v.Components[i].Name == "letsencrypt" {
			issuer = &v.Components[i]
		}
	}
	if issuer == nil || !issuer.Conditional || issuer.Action != "install" {
		t.Fatalf("issuer: %+v", issuer)
	}
	// Clearing the email turns staging off with it.
	rec = do(h, "PUT", base+"/tls", `{"email":"","staging":true}`, cookie)
	v = platformView{}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.ACMEEmail != "" || v.ACMEStaging || v.Changes != 6 {
		t.Fatalf("cleared: %+v", v)
	}
	if rec := do(h, "PUT", "/api/clusters/999/tls", `{"email":""}`, cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown cluster: %d", rec.Code)
	}
}

func TestOffsiteAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)
	url := fmt.Sprintf("/api/clusters/%d/offsite", c.ID)

	rec = do(h, "GET", url, "", cookie)
	var v deploy.OffsiteView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Code != http.StatusOK || v.Enabled {
		t.Fatalf("new cluster: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{
		`{"bucket":"my-backups","access_key_id":"AK","secret_access_key":"s"}`,
		`{"region":"eu-west-1","bucket":"BAD","access_key_id":"AK","secret_access_key":"s"}`,
		`{"region":"eu-west-1","bucket":"my-backups","prefix":"../x","access_key_id":"AK","secret_access_key":"s"}`,
		`{"region":"eu-west-1","bucket":"my-backups","access_key_id":"AK"}`,
	} {
		if rec := do(h, "PUT", url, bad, cookie); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	rec = do(h, "PUT", url, `{"region":" eu-west-1 ","bucket":"my-backups","prefix":"/minikloud/","access_key_id":"AKIAEXAMPLE","secret_access_key":"s3cr3t"}`, cookie)
	v = deploy.OffsiteView{}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Code != http.StatusOK || !v.Enabled || v.Region != "eu-west-1" || v.Prefix != "minikloud" {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	// The secret is never returned.
	if strings.Contains(rec.Body.String(), "s3cr3t") {
		t.Fatalf("the secret is in the response: %s", rec.Body)
	}
	if rec := do(h, "GET", url, "", cookie); strings.Contains(rec.Body.String(), "s3cr3t") || !strings.Contains(rec.Body.String(), "AKIAEXAMPLE") {
		t.Fatalf("get: %s", rec.Body)
	}
	// Changing the bucket does not need the secret again.
	if rec := do(h, "PUT", url, `{"region":"eu-west-1","bucket":"other-bucket","access_key_id":"AKIAEXAMPLE"}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("change: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", url, `{}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", url, "", cookie); strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("still on: %s", rec.Body)
	}
	if rec := do(h, "GET", "/api/clusters/999/offsite", "", cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown cluster: %d", rec.Code)
	}
}

func TestPortalNeedsALogin(t *testing.T) {
	srv, _ := newTestServer(t, fstest.MapFS{"index.html": {Data: []byte("x")}})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/portal/1/grafana/", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Fatalf("a visitor without a session got %d %q, want a redirect to /login", rec.Code, rec.Header().Get("Location"))
	}
}

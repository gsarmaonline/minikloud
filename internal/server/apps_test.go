package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestImportComposeAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)

	body := `{"name":"acme","files":[{"name":"compose.yaml","content":` + jsonString(`
services:
  web:
    image: ghcr.io/acme/web:2
    ports: ["8000:8000"]
  db:
    image: postgres:16
    environment: {POSTGRES_PASSWORD: pw}
`) + `}]}`
	rec := do(h, "POST", "/api/compose/import", body, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var out importResponse
	json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.Deployable || !strings.Contains(out.Spec, "name: acme") || !strings.Contains(out.Spec, "engine: postgres") {
		t.Fatalf("import: %+v", out)
	}

	rec = do(h, "POST", "/api/compose/import", `{"files":[]}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no files: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", "/api/compose/import", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rec.Code)
	}
}

func TestAppsAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)

	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)

	const text = `name: shop
secrets:
  KEY: hunter2
attachments:
  db:
    engine: postgres
    version: "16"
services:
  web:
    port: 8000
    domains: [shop.example.com]
`
	create := fmt.Sprintf(`{"cluster_id":%d,"spec":%s}`, c.ID, jsonString(text))
	rec = do(h, "POST", "/api/apps", create, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var app appView
	json.Unmarshal(rec.Body.Bytes(), &app)
	if app.Status != "draft" || app.ClusterName != "prod" || strings.Contains(app.Spec, "hunter2") ||
		!strings.Contains(app.Spec, "KEY") || !strings.Contains(app.Problem, "no image") {
		t.Fatalf("created: %+v", app)
	}
	if len(app.URLs) != 1 || app.URLs[0] != "http://shop.example.com" {
		t.Fatalf("urls: %v", app.URLs)
	}
	if strings.Contains(app.Spec, "password: \n") || !strings.Contains(app.Spec, "username: app") {
		t.Fatalf("attachment defaults missing:\n%s", app.Spec)
	}

	if rec := do(h, "POST", "/api/apps", create, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]int{
		`{"cluster_id":999,"spec":` + jsonString(text) + `}`:           http.StatusNotFound,
		fmt.Sprintf(`{"cluster_id":%d,"spec":"name: Bad Name"}`, c.ID): http.StatusBadRequest,
		fmt.Sprintf(`{"cluster_id":%d,"spec":"nope: 1"}`, c.ID):        http.StatusBadRequest,
	} {
		if rec := do(h, "POST", "/api/apps", body, cookie); rec.Code != want {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	base := fmt.Sprintf("/api/apps/%d", app.ID)
	if rec := do(h, "GET", base, "", cookie); rec.Code != http.StatusOK {
		t.Fatalf("get: %d", rec.Code)
	}
	rec = do(h, "GET", "/api/apps", "", cookie)
	var list []appView
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 1 || list[0].Spec != "" {
		t.Fatalf("list: %s", rec.Body)
	}

	// Complete the spec through the public form: the secret stays.
	edited := strings.Replace(app.Spec, "web:\n", "web:\n        image: ghcr.io/acme/web:2\n", 1)
	rec = do(h, "PUT", base+"/spec", `{"spec":`+jsonString(edited)+`}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	app = appView{} // omitted fields must not keep their old values
	json.Unmarshal(rec.Body.Bytes(), &app)
	if app.Problem != "" {
		t.Fatalf("still has a problem: %s\n%s", app.Problem, edited)
	}
	rec = do(h, "PUT", base+"/spec", `{"spec":`+jsonString(strings.Replace(edited, "name: shop", "name: other", 1))+`}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}

	// Backups: the policy shows for a draft, and nothing can run before a deploy.
	rec = do(h, "GET", base+"/backups", "", cookie)
	var bv backupsView
	json.Unmarshal(rec.Body.Bytes(), &bv)
	if rec.Code != http.StatusOK || len(bv.Settings) != 1 || !bv.Settings[0].Enabled || bv.Settings[0].Keep != 7 || len(bv.Backups) != 0 {
		t.Fatalf("backups: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/backups", `{"attachment":"db"}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("backup before deploy: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{"attachment":"db","file":"../x"}`, `{"attachment":"nope","file":"nope-1.dump"}`} {
		if rec := do(h, "POST", base+"/backups/restore", body, cookie); rec.Code != http.StatusBadRequest {
			t.Fatalf("restore %s: %d %s", body, rec.Code, rec.Body)
		}
	}

	// No k3s server in this cluster.
	if rec := do(h, "POST", base+"/deploy", `{}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("deploy: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", base+"/status", "", cookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"workloads":[]`) {
		t.Fatalf("status of a draft: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", fmt.Sprintf("/api/clusters/%d", c.ID), "", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("delete cluster with apps: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "DELETE", base, "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", base, "", cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted: %d", rec.Code)
	}
	for _, p := range []string{"/api/apps", "/api/apps/1", "/api/clusters/1/platform/health"} {
		if rec := do(h, "GET", p, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a session: %d", p, rec.Code)
		}
	}
}

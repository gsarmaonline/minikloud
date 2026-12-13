package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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

	// Scale: replicas and size change in the spec, and the secret stays.
	rec = do(h, "PUT", base+"/scale", `{"services":{"web":{"replicas":3,"size":"large"}}}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("scale: %d %s", rec.Code, rec.Body)
	}
	var scaled struct {
		App appView `json:"app"`
	}
	json.Unmarshal(rec.Body.Bytes(), &scaled)
	if !strings.Contains(scaled.App.Spec, "replicas: 3") || !strings.Contains(scaled.App.Spec, "size: large") {
		t.Fatalf("scaled spec:\n%s", scaled.App.Spec)
	}
	for body, want := range map[string]int{
		`{"services":{"web":{"replicas":0}}}`:               http.StatusBadRequest,
		`{"services":{"web":{"replicas":2,"size":"huge"}}}`: http.StatusBadRequest,
		`{"services":{"nope":{"replicas":2}}}`:              http.StatusBadRequest,
		`{}`:                                                http.StatusBadRequest,
	} {
		if rec := do(h, "PUT", base+"/scale", body, cookie); rec.Code != want {
			t.Fatalf("scale %s: %d %s", body, rec.Code, rec.Body)
		}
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

func TestHookAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)
	create := func(name, svc string) int64 {
		text := "name: " + name + "\nservices:\n  web:\n    port: 8000\n" + svc
		rec := do(h, "POST", "/api/apps", fmt.Sprintf(`{"cluster_id":%d,"spec":%s}`, c.ID, jsonString(text)), cookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body)
		}
		var a appView
		json.Unmarshal(rec.Body.Bytes(), &a)
		return a.ID
	}
	img := create("plain", "    image: nginx\n")
	git := create("built", "    build:\n      repo: https://github.com/a/b\n")

	var hv hookView
	rec = do(h, "GET", fmt.Sprintf("/api/apps/%d/hook", git), "", cookie)
	json.Unmarshal(rec.Body.Bytes(), &hv)
	if rec.Code != 200 || !hv.Builds || !strings.HasPrefix(hv.Path, fmt.Sprintf("/api/hooks/%d/", git)) {
		t.Fatalf("hook: %d %s", rec.Code, rec.Body)
	}
	var again hookView
	json.Unmarshal(do(h, "GET", fmt.Sprintf("/api/apps/%d/hook", git), "", cookie).Body.Bytes(), &again)
	if again.Path != hv.Path {
		t.Error("the hook URL changed between reads")
	}
	if rec := do(h, "GET", fmt.Sprintf("/api/apps/%d/hook", git), ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("hook URL without a session: %d", rec.Code)
	}

	// The call needs no session and no JSON content type; a wrong secret is a 404.
	call := func(path string) int { return do(h, "POST", path, "").Code }
	if code := call(fmt.Sprintf("/api/hooks/%d/wrong", git)); code != http.StatusNotFound {
		t.Errorf("wrong secret: %d", code)
	}
	if code := call("/api/hooks/999/" + strings.TrimPrefix(hv.Path, fmt.Sprintf("/api/hooks/%d/", git))); code != http.StatusNotFound {
		t.Errorf("unknown app: %d", code)
	}
	// The app is a draft on a cluster without k3s, so the deploy is refused,
	// but only after the secret was accepted.
	if code := call(hv.Path); code == http.StatusNotFound || code == http.StatusUnauthorized {
		t.Errorf("right secret: %d", code)
	}

	// An app without a build has nothing to rebuild on a push.
	var pv hookView
	json.Unmarshal(do(h, "GET", fmt.Sprintf("/api/apps/%d/hook", img), "", cookie).Body.Bytes(), &pv)
	if pv.Builds || call(pv.Path) != http.StatusBadRequest {
		t.Errorf("hook of an app without a build: %+v", pv)
	}

	// Rotating stops the old URL.
	var rot hookView
	json.Unmarshal(do(h, "POST", fmt.Sprintf("/api/apps/%d/hook", git), `{}`, cookie).Body.Bytes(), &rot)
	if rot.Path == hv.Path || call(hv.Path) != http.StatusNotFound {
		t.Errorf("the old URL still works after rotating")
	}

	rec = do(h, "GET", fmt.Sprintf("/api/apps/%d/releases", git), "", cookie)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("releases of an app that never deployed: %d %s", rec.Code, rec.Body)
	}
}

func TestAlertsAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)
	path := fmt.Sprintf("/api/clusters/%d/alerts", c.ID)

	if rec := do(h, "POST", path+"/test", `{}`, cookie); rec.Code != http.StatusConflict && rec.Code != http.StatusBadRequest {
		t.Errorf("test with no webhook: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", path, `{"url":"not a url"}`, cookie); rec.Code != http.StatusBadRequest {
		t.Errorf("bad url: %d", rec.Code)
	}
	var got []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = append(got, r.URL.Path) }))
	defer hook.Close()
	rec = do(h, "PUT", path, `{"url":`+jsonString(hook.URL+"/services/T000/secret")+`}`, cookie)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", path, "", cookie); strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("get shows the webhook secret: %s", rec.Body)
	}
	if rec := do(h, "POST", path+"/test", `{}`, cookie); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) || len(got) != 1 {
		t.Errorf("test: %d %s %v", rec.Code, rec.Body, got)
	}
	if rec := do(h, "PUT", path, `{"url":""}`, cookie); !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Errorf("off: %s", rec.Body)
	}
}

func TestEnvironmentsAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	var c struct{ ID int64 }
	json.Unmarshal(do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie).Body.Bytes(), &c)

	if rec := do(h, "POST", "/api/environments", `{"name":"Not_Valid"}`, cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad name: %d", rec.Code)
	}
	for _, n := range []string{"dev", "prod"} {
		if rec := do(h, "POST", "/api/environments", fmt.Sprintf(`{"name":%q,"cluster_id":%d}`, n, c.ID), cookie); rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", n, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "POST", "/api/environments", `{"name":"dev"}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d", rec.Code)
	}

	const text = `name: shop
secrets: {KEY: devkey}
attachments:
  db: {engine: postgres, version: "16"}
services:
  web:
    image: nginx
    port: 80
    replicas: 1
    domains: [dev.shop.test]
envs:
  prod:
    secrets: {KEY: ""}
    services:
      web: {replicas: 3, domains: [shop.test]}
`
	rec := do(h, "POST", "/api/apps", fmt.Sprintf(`{"spec":%s,"environment":"dev"}`, jsonString(text)), cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create in dev: %d %s", rec.Code, rec.Body)
	}
	var dev appView
	json.Unmarshal(rec.Body.Bytes(), &dev)
	if dev.Name != "shop-dev" || dev.Base != "shop" || dev.Environment != "dev" || dev.ClusterID != c.ID ||
		len(dev.URLs) != 1 || dev.URLs[0] != "http://dev.shop.test" {
		t.Fatalf("dev: %+v", dev)
	}

	// Another environment: the same spec, no secrets, a database of its own.
	rec = do(h, "POST", fmt.Sprintf("/api/apps/%d/environments", dev.ID), `{"environment":"prod"}`, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add to prod: %d %s", rec.Code, rec.Body)
	}
	var prod appView
	json.Unmarshal(rec.Body.Bytes(), &prod)
	if prod.Name != "shop-prod" || prod.Base != "shop" || prod.Environment != "prod" || strings.Contains(prod.Spec, "devkey") ||
		len(prod.URLs) != 1 || prod.URLs[0] != "http://shop.test" {
		t.Fatalf("prod: %+v", prod)
	}

	// Scaling dev is an override of dev: prod keeps its own.
	rec = do(h, "PUT", fmt.Sprintf("/api/apps/%d/scale", dev.ID), `{"services":{"web":{"replicas":2}}}`, cookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "dev:") {
		t.Fatalf("scale dev: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", fmt.Sprintf("/api/apps/%d", prod.ID), "", cookie)
	if !strings.Contains(rec.Body.String(), "replicas: 3") || strings.Contains(rec.Body.String(), "replicas: 2") {
		t.Fatalf("prod after scaling dev: %s", rec.Body)
	}
	if rec := do(h, "POST", fmt.Sprintf("/api/apps/%d/environments", dev.ID), `{"environment":"prod"}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("add twice: %d", rec.Code)
	}
	if rec := do(h, "POST", fmt.Sprintf("/api/apps/%d/environments", dev.ID), `{"environment":"nowhere"}`, cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown environment: %d %s", rec.Code, rec.Body)
	}
	a, _ := st.App(t.Context(), dev.ID)
	b, _ := st.App(t.Context(), prod.ID)
	if string(a.Spec) == string(b.Spec) {
		t.Error("the deployments share a sealed spec")
	}

	// An edit for all environments keeps each one's name and secrets.
	edited := strings.Replace(text, "image: nginx", "image: nginx:1.27", 1)
	rec = do(h, "PUT", fmt.Sprintf("/api/apps/%d/spec", dev.ID), fmt.Sprintf(`{"spec":%s,"all":true}`, jsonString(edited)), cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update all: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", fmt.Sprintf("/api/apps/%d", prod.ID), "", cookie)
	json.Unmarshal(rec.Body.Bytes(), &prod)
	if !strings.Contains(prod.Spec, "nginx:1.27") || !strings.Contains(prod.Spec, "name: shop-prod") {
		t.Fatalf("prod after update all:\n%s", prod.Spec)
	}
	// An edit for one leaves the other alone.
	rec = do(h, "PUT", fmt.Sprintf("/api/apps/%d/spec", dev.ID), fmt.Sprintf(`{"spec":%s}`, jsonString(strings.Replace(strings.Replace(edited, "nginx:1.27", "nginx:1.28", 1), "shop", "shop-dev", 1))), cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update one: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", fmt.Sprintf("/api/apps/%d", prod.ID), "", cookie)
	json.Unmarshal(rec.Body.Bytes(), &prod)
	if strings.Contains(prod.Spec, "1.28") {
		t.Error("an edit of one environment reached another")
	}

	// Environments with apps cannot be deleted; empty ones can.
	var envs []environmentView
	json.Unmarshal(do(h, "GET", "/api/environments", "", cookie).Body.Bytes(), &envs)
	if len(envs) != 2 || envs[0].Name != "dev" || envs[0].Apps != 1 {
		t.Fatalf("environments: %+v", envs)
	}
	if rec := do(h, "DELETE", fmt.Sprintf("/api/environments/%d", envs[0].ID), "", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("delete with apps: %d %s", rec.Code, rec.Body)
	}
	do(h, "POST", "/api/environments", `{"name":"empty"}`, cookie)
	json.Unmarshal(do(h, "GET", "/api/environments", "", cookie).Body.Bytes(), &envs)
	for _, e := range envs {
		if e.Name == "empty" {
			if rec := do(h, "DELETE", fmt.Sprintf("/api/environments/%d", e.ID), "", cookie); rec.Code != http.StatusNoContent {
				t.Fatalf("delete empty: %d", rec.Code)
			}
		}
	}
}

func TestProtectedEnvironmentAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	var c struct{ ID int64 }
	json.Unmarshal(do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie).Body.Bytes(), &c)
	var env environmentView
	rec := do(h, "POST", "/api/environments", fmt.Sprintf(`{"name":"live","cluster_id":%d,"protected":true}`, c.ID), cookie)
	json.Unmarshal(rec.Body.Bytes(), &env)
	if rec.Code != http.StatusCreated || !env.Protected {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", "/api/apps", `{"environment":"live","spec":`+jsonString("name: shop\nservices:\n  web: {image: nginx, port: 80}\n")+`}`, cookie)
	var app appView
	json.Unmarshal(rec.Body.Bytes(), &app)
	if rec.Code != http.StatusCreated || !app.Protected {
		t.Fatalf("create app: %d %s", rec.Code, rec.Body)
	}
	base := fmt.Sprintf("/api/apps/%d", app.ID)

	// Every change that does something to the app asks for its name.
	for _, req := range [][2]string{
		{"POST", base + "/deploy"},
		{"POST", base + "/releases/1/rollback"},
		{"POST", base + "/backups/restore"},
		{"POST", base + "/promote?from=1"},
		{"DELETE", base},
	} {
		for _, suffix := range []string{"", "?confirm=other", "&confirm=other"} {
			path := req[1] + suffix
			if strings.Contains(req[1], "?") && suffix == "?confirm=other" || !strings.Contains(req[1], "?") && suffix == "&confirm=other" {
				continue
			}
			rec := do(h, req[0], path, `{"attachment":"db","file":"x.dump"}`, cookie)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "protected environment live") {
				t.Errorf("%s %s: %d %s", req[0], path, rec.Code, rec.Body)
			}
		}
	}
	if _, err := st.App(t.Context(), app.ID); err != nil {
		t.Fatalf("a refused delete removed the app: %v", err)
	}
	// With the name it goes on to the usual checks (this cluster has no k3s).
	rec = do(h, "POST", base+"/deploy?confirm=shop-live", `{}`, cookie)
	if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "protected") || !strings.Contains(rec.Body.String(), "k3s") {
		t.Fatalf("confirmed deploy: %d %s", rec.Code, rec.Body)
	}

	// Protection can be turned off, and then nothing is asked.
	if rec := do(h, "PATCH", fmt.Sprintf("/api/environments/%d", env.ID), `{"protected":false}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("unprotect: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(do(h, "GET", "/api/environments", "", cookie).Body.Bytes(), &[]environmentView{})
	var envs []environmentView
	json.Unmarshal(do(h, "GET", "/api/environments", "", cookie).Body.Bytes(), &envs)
	if envs[0].Protected || envs[0].ClusterID == nil {
		t.Fatalf("after unprotect (the cluster must stay): %+v", envs[0])
	}
	if rec := do(h, "DELETE", base, "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unprotected: %d %s", rec.Code, rec.Body)
	}
}

func TestTailscaleKeyAPI(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	if rec := do(h, "GET", "/api/tailscale", "", cookie); !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatalf("before: %s", rec.Body)
	}
	if rec := do(h, "PUT", "/api/tailscale", `{"auth_key":"not a key"}`, cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad key: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, "PUT", "/api/tailscale", `{"auth_key":"tskey-auth-abcdef123456"}`, cookie)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "abcdef") {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/api/tailscale", "", cookie); !strings.Contains(rec.Body.String(), `"configured":true`) || strings.Contains(rec.Body.String(), "abcdef") {
		t.Fatalf("after: %s", rec.Body)
	}
	if rec := do(h, "DELETE", "/api/tailscale", "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/tailscale", "", cookie); !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatalf("removed: %s", rec.Body)
	}
	if rec := do(h, "GET", "/api/tailscale", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d", rec.Code)
	}
}

func TestAPITokens(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)

	rec := do(h, "POST", "/api/tokens", `{"name":"laptop"}`, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var made struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil || !strings.HasPrefix(made.Token, "mk_") {
		t.Fatalf("token: %s", rec.Body)
	}

	withToken := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}
	if rec := withToken("GET", "/api/apps", "", made.Token); rec.Code != http.StatusOK {
		t.Fatalf("with token: %d %s", rec.Code, rec.Body)
	}
	if rec := withToken("GET", "/api/apps", "", "mk_wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", rec.Code)
	}

	// The list never shows the secret, and records use.
	rec = do(h, "GET", "/api/tokens", "", cookie)
	if strings.Contains(rec.Body.String(), made.Token) || !strings.Contains(rec.Body.String(), "laptop") ||
		strings.Contains(rec.Body.String(), `"last_used_at":null`) {
		t.Fatalf("list: %s", rec.Body)
	}

	if rec := do(h, "DELETE", "/api/tokens/"+strconv.FormatInt(made.ID, 10), "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d", rec.Code)
	}
	if rec := withToken("GET", "/api/apps", "", made.Token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token still works: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/tokens", `{"name":""}`, cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty name: %d", rec.Code)
	}
}

func TestBackupWarningsAndVerifyRoute(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	c, err := st.CreateCluster(t.Context(), "c1", "tok")
	if err != nil {
		t.Fatal(err)
	}
	spec := "name: shop\nattachments:\n  db:\n    engine: postgres\n    version: \"16\"\nservices:\n  web:\n    image: nginx\n    port: 80\n"
	body := fmt.Sprintf(`{"cluster_id":%d,"spec":%s}`, c.ID, jsonString(spec))
	rec := do(h, "POST", "/api/apps", body, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var app struct {
		ID       int64    `json:"id"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &app); err != nil {
		t.Fatal(err)
	}
	if len(app.Warnings) != 1 || !strings.Contains(app.Warnings[0], "db") || !strings.Contains(app.Warnings[0], "offsite") {
		t.Fatalf("warnings: %v", app.Warnings)
	}
	id := strconv.FormatInt(app.ID, 10)

	// The route checks its input before starting anything.
	for body, want := range map[string]int{
		`{"attachment":"nope"}`:              http.StatusBadRequest,
		`{"attachment":"db","offsite":true}`: http.StatusBadRequest, // no bucket
		`{"attachment":"db","file":"x.rdb"}`: http.StatusBadRequest,
		`not json`:                           http.StatusBadRequest,
	} {
		if rec := do(h, "POST", "/api/apps/"+id+"/backups/verify", body, cookie); rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "POST", "/api/apps/"+id+"/backups/verify", `{"attachment":"db"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a login: %d", rec.Code)
	}
	// Not deployed yet: nothing to test.
	if rec := do(h, "POST", "/api/apps/"+id+"/backups/verify", `{"attachment":"db"}`, cookie); rec.Code == http.StatusAccepted {
		t.Errorf("a draft was tested: %d", rec.Code)
	}
}

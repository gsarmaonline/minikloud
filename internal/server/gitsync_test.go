package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitSyncSettingsAndWebhook(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)

	var v struct {
		Mode     string `json:"mode"`
		HookPath string `json:"hook_path"`
		HasToken bool   `json:"has_token"`
	}
	json.Unmarshal(do(h, "GET", "/api/git-sync", "", cookie).Body.Bytes(), &v)
	if v.Mode != "off" || !strings.HasPrefix(v.HookPath, "/api/git-sync/hook/") {
		t.Fatalf("defaults: %+v", v)
	}

	for _, body := range []string{
		`{"repo":"git@github.com:acme/config.git","mode":"export"}`,
		`{"repo":"https://user:pw@github.com/acme/config.git","mode":"export"}`,
		`{"repo":"","mode":"sync"}`,
		`{"repo":"https://github.com/acme/config","mode":"nonsense"}`,
	} {
		if rec := do(h, "PUT", "/api/git-sync", body, cookie); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec := do(h, "PUT", "/api/git-sync", `{"repo":"https://github.com/acme/config.git","mode":"export","token":"ghp_secret"}`, cookie)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "ghp_secret") || !strings.Contains(rec.Body.String(), `"has_token":true`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	// A save without a token keeps the one saved.
	rec = do(h, "PUT", "/api/git-sync", `{"repo":"https://github.com/acme/config.git","mode":"export"}`, cookie)
	if !strings.Contains(rec.Body.String(), `"has_token":true`) {
		t.Fatalf("the token was dropped: %s", rec.Body)
	}

	push := func(path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		for k, val := range hdr {
			req.Header.Set(k, val)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	gh := map[string]string{"X-GitHub-Event": "push"}
	event := func(branch, repo string) string {
		return fmt.Sprintf(`{"ref":"refs/heads/%s","after":"%s","repository":{"clone_url":"%s","default_branch":"main"}}`, branch, strings.Repeat("a", 40), repo)
	}
	json.Unmarshal(do(h, "GET", "/api/git-sync", "", cookie).Body.Bytes(), &v)

	if w := push("/api/git-sync/hook/wrong", event("main", "https://github.com/acme/config.git"), gh); w.Code != http.StatusNotFound {
		t.Fatalf("a wrong secret: %d", w.Code)
	}
	if w := push(v.HookPath, event("main", "https://github.com/acme/config.git"), gh); w.Code != 200 || !strings.Contains(w.Body.String(), "not in sync mode") {
		t.Fatalf("export mode does not apply pushes: %d %s", w.Code, w.Body)
	}

	if rec := do(h, "PUT", "/api/git-sync", `{"repo":"https://github.com/acme/config.git","branch":"main","mode":"sync"}`, cookie); rec.Code != 200 {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body)
	}
	cases := []struct {
		name, body string
		code       int
		want       string
	}{
		{"its branch", event("main", "https://github.com/Acme/config"), 202, "queued"},
		{"another branch", event("feature", "https://github.com/acme/config.git"), 200, "follows main"},
		{"another repository", event("main", "https://github.com/acme/other.git"), 200, "another repository"},
	}
	for _, c := range cases {
		if w := push(v.HookPath, c.body, gh); w.Code != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
	if w := push(v.HookPath, event("main", "https://github.com/acme/config.git"), map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + strings.Repeat("0", 64)}); w.Code != http.StatusUnauthorized {
		t.Errorf("a wrong signature: %d", w.Code)
	}
}

// While sync is on, a change made in minikloud goes through the repository.
// Here the repository cannot be reached, so the change is refused and nothing
// is saved: the repository is the source, and a change it does not hold would
// be undone.
func TestChangesGoThroughTheRepositoryWhileSyncIsOn(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	var c struct{ ID int64 }
	json.Unmarshal(do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie).Body.Bytes(), &c)
	text := "name: shop\nservices:\n  web:\n    image: nginx\n    port: 80\n"
	var a appView
	rec := do(h, "POST", "/api/apps", fmt.Sprintf(`{"cluster_id":%d,"spec":%s}`, c.ID, jsonString(text)), cookie)
	json.Unmarshal(rec.Body.Bytes(), &a)

	edit := func() *httptest.ResponseRecorder {
		return do(h, "PUT", fmt.Sprintf("/api/apps/%d/spec", a.ID), fmt.Sprintf(`{"spec":%s}`, jsonString(text+"    replicas: 2\n")), cookie)
	}
	if rec := edit(); rec.Code != 200 {
		t.Fatalf("an app outside git sync can be edited: %d %s", rec.Code, rec.Body)
	}

	ctx := context.Background()
	// An unreachable repository, so nothing can be committed.
	if rec := do(h, "PUT", "/api/git-sync", `{"repo":"http://127.0.0.1:1/config.git","mode":"sync"}`, cookie); rec.Code != 200 {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body)
	}
	report := `{"mode":"sync","items":[{"kind":"app","cluster":"prod","name":"shop","path":"clusters/prod/apps/shop.yaml","action":"unchanged"}]}`
	if err := st.RecordGitSyncRun(ctx, "abc123", "", []byte(report)); err != nil {
		t.Fatal(err)
	}
	var v appView
	json.Unmarshal(do(h, "GET", fmt.Sprintf("/api/apps/%d", a.ID), "", cookie).Body.Bytes(), &v)
	if v.ManagedBy != "clusters/prod/apps/shop.yaml" || v.GitCommit != "abc123" {
		t.Errorf("the app does not say where it is managed and from which commit: %+v", v)
	}

	rec = edit()
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "could not write to the repository") {
		t.Fatalf("editing while the repository is unreachable: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(do(h, "GET", fmt.Sprintf("/api/apps/%d", a.ID), "", cookie).Body.Bytes(), &v)
	if !strings.Contains(v.Spec, "replicas: 2") {
		t.Errorf("the first edit is gone: %s", v.Spec)
	}
	if strings.Contains(v.Spec, "replicas: 3") {
		t.Error("an edit that could not be committed was saved")
	}
	if rec := do(h, "DELETE", fmt.Sprintf("/api/apps/%d", a.ID), "", cookie); rec.Code != http.StatusBadGateway {
		t.Fatalf("deleting while the repository is unreachable: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", fmt.Sprintf("/api/apps/%d", a.ID), "", cookie); rec.Code != 200 {
		t.Fatalf("the app was deleted: %d", rec.Code)
	}
	// A new app and a cluster setting are refused the same way.
	other := fmt.Sprintf(`{"cluster_id":%d,"spec":%s}`, c.ID, jsonString("name: blog\nservices:\n  web:\n    image: ghost\n    port: 2368\n"))
	if rec := do(h, "POST", "/api/apps", other, cookie); rec.Code != http.StatusBadGateway {
		t.Fatalf("creating while the repository is unreachable: %d %s", rec.Code, rec.Body)
	}
	if apps, _ := st.ListApps(ctx); len(apps) != 1 {
		t.Errorf("an app was created that is not in the repository: %d", len(apps))
	}
	if rec := do(h, "PUT", fmt.Sprintf("/api/clusters/%d/tls", c.ID), `{"email":"ops@example.com"}`, cookie); rec.Code != http.StatusBadGateway {
		t.Fatalf("changing TLS while the repository is unreachable: %d %s", rec.Code, rec.Body)
	}
	if cl, _ := st.Cluster(ctx, c.ID); cl.ACMEEmail != "" {
		t.Error("a cluster change that could not be committed was kept")
	}

	// Turning sync off gives it all back.
	do(h, "PUT", "/api/git-sync", `{"repo":"http://127.0.0.1:1/config.git","mode":"off"}`, cookie)
	if rec := edit(); rec.Code != 200 {
		t.Fatalf("after turning sync off: %d %s", rec.Code, rec.Body)
	}
}

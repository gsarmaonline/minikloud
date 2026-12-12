package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const githubPush = `{"ref":"refs/heads/staging","after":"0123456789abcdef0123456789abcdef01234567","deleted":false,
 "repository":{"clone_url":"https://github.com/acme/shop.git","html_url":"https://github.com/acme/shop","default_branch":"main"}}`

func TestParseGitHubPush(t *testing.T) {
	h := http.Header{"X-Github-Event": {"push"}}
	p, ignore, err := parsePush(h, []byte(githubPush))
	if err != nil || ignore != "" || p == nil {
		t.Fatalf("%v %q %v", p, ignore, err)
	}
	if p.Branch != "staging" || p.Commit != "0123456789abcdef0123456789abcdef01234567" || p.DefaultBranch != "main" || len(p.Repos) != 2 {
		t.Fatalf("%+v", p)
	}
	for event, want := range map[string]string{"ping": "ping", "issues": "not a push"} {
		if _, ig, _ := parsePush(http.Header{"X-Github-Event": {event}}, []byte(`{}`)); !strings.Contains(ig, want) {
			t.Errorf("%s: %q", event, ig)
		}
	}
	deleted := `{"ref":"refs/heads/x","after":"` + zeroCommit + `","deleted":true}`
	if _, ig, _ := parsePush(h, []byte(deleted)); !strings.Contains(ig, "deleted") {
		t.Errorf("a deleted branch: %q", ig)
	}
	tag := `{"ref":"refs/tags/v1","after":"abc"}`
	if p, _, _ := parsePush(h, []byte(tag)); p == nil || p.Tag != "v1" || p.Branch != "" {
		t.Errorf("a tag: %+v", p)
	}
}

func TestParseGitLabPush(t *testing.T) {
	body := `{"ref":"refs/heads/main","checkout_sha":"abc123","project":{"git_http_url":"https://gitlab.com/acme/shop.git","default_branch":"main"}}`
	p, ignore, err := parsePush(http.Header{"X-Gitlab-Event": {"Push Hook"}}, []byte(body))
	if err != nil || ignore != "" || p.Branch != "main" || p.Commit != "abc123" || p.Repos[0] != "https://gitlab.com/acme/shop.git" {
		t.Fatalf("%+v %q %v", p, ignore, err)
	}
	if _, ig, _ := parsePush(http.Header{"X-Gitlab-Event": {"Merge Request Hook"}}, []byte(`{}`)); ig == "" {
		t.Error("a merge request event was taken for a push")
	}
}

func TestAnUnknownSenderIsNotFiltered(t *testing.T) {
	p, ignore, err := parsePush(http.Header{}, nil)
	if p != nil || ignore != "" || err != nil {
		t.Fatalf("%+v %q %v", p, ignore, err)
	}
}

func TestPushSignatures(t *testing.T) {
	body := []byte(githubPush)
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(body)
	sum := hex.EncodeToString(mac.Sum(nil))

	cases := []struct {
		name   string
		h      http.Header
		signed bool
		bad    bool
	}{
		{"github ok", http.Header{"X-Hub-Signature-256": {"sha256=" + sum}}, true, false},
		{"github wrong", http.Header{"X-Hub-Signature-256": {"sha256=" + strings.Repeat("0", 64)}}, true, true},
		{"github not hex", http.Header{"X-Hub-Signature-256": {"sha256=zz"}}, true, true},
		{"gitea ok", http.Header{"X-Gitea-Signature": {sum}}, true, false},
		{"gitlab ok", http.Header{"X-Gitlab-Token": {"s3cret"}}, true, false},
		{"gitlab wrong", http.Header{"X-Gitlab-Token": {"other"}}, true, true},
		{"unsigned", http.Header{}, false, false},
	}
	for _, c := range cases {
		signed, err := checkSignature(c.h, body, "s3cret")
		if signed != c.signed || (err != nil) != c.bad {
			t.Errorf("%s: signed=%v err=%v", c.name, signed, err)
		}
	}
	// A signature over other bytes is wrong.
	if _, err := checkSignature(http.Header{"X-Hub-Signature-256": {"sha256=" + sum}}, []byte(githubPush+" "), "s3cret"); err == nil {
		t.Error("a signature of other bytes was accepted")
	}
}

func TestHookRefusesWrongSignaturesAndIgnoresOtherBranches(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	rec := do(h, "POST", "/api/clusters", `{"name":"prod"}`, cookie)
	var c struct{ ID int64 }
	json.Unmarshal(rec.Body.Bytes(), &c)
	text := "name: built\nservices:\n  web:\n    port: 8000\n    build:\n      repo: https://github.com/acme/shop\n      ref: staging\n"
	rec = do(h, "POST", "/api/apps", fmt.Sprintf(`{"cluster_id":%d,"spec":%s}`, c.ID, jsonString(text)), cookie)
	var a appView
	json.Unmarshal(rec.Body.Bytes(), &a)

	var hv hookView
	json.Unmarshal(do(h, "GET", fmt.Sprintf("/api/apps/%d/hook", a.ID), "", cookie).Body.Bytes(), &hv)
	if hv.Secret == "" || hv.RequireSigned {
		t.Fatalf("a new app has a signing secret that is not yet required: %+v", hv)
	}

	push := func(body string, header map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", hv.Path, strings.NewReader(body))
		for k, v := range header {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	sign := func(body, secret string) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(body))
		return "sha256=" + hex.EncodeToString(m.Sum(nil))
	}
	gh := func(extra map[string]string) map[string]string {
		m := map[string]string{"X-GitHub-Event": "push", "Content-Type": "application/json"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// Another branch: nothing is deployed, and it is not an error.
	other := strings.Replace(githubPush, "refs/heads/staging", "refs/heads/feature-x", 1)
	if w := push(other, gh(nil)); w.Code != 200 || !strings.Contains(w.Body.String(), "ignored") || !strings.Contains(w.Body.String(), "feature-x") {
		t.Fatalf("another branch: %d %s", w.Code, w.Body)
	}
	if w := push(`{}`, gh(map[string]string{"X-GitHub-Event": "ping"})); w.Code != 200 || !strings.Contains(w.Body.String(), "ping") {
		t.Fatalf("ping: %d %s", w.Code, w.Body)
	}
	// A signature that does not match is refused, even though signing is optional.
	if w := push(githubPush, gh(map[string]string{"X-Hub-Signature-256": sign(githubPush, "wrong")})); w.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong signature: %d", w.Code)
	}
	// A right one gets as far as the deploy, which the test cluster refuses.
	if w := push(githubPush, gh(map[string]string{"X-Hub-Signature-256": sign(githubPush, hv.Secret)})); w.Code == http.StatusUnauthorized || w.Code == http.StatusNotFound {
		t.Fatalf("a right signature: %d %s", w.Code, w.Body)
	}

	// Once signing is required, an unsigned push is refused, and a signed one is not.
	if rec := do(h, "PUT", fmt.Sprintf("/api/apps/%d/hook", a.ID), `{"require_signed":true}`, cookie); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"require_signed":true`) {
		t.Fatalf("require signing: %d %s", rec.Code, rec.Body)
	}
	if w := push(githubPush, gh(nil)); w.Code != http.StatusUnauthorized {
		t.Fatalf("an unsigned push to an app that requires signing: %d", w.Code)
	}
	if w := push(other, gh(map[string]string{"X-Hub-Signature-256": sign(other, hv.Secret)})); w.Code != 200 {
		t.Fatalf("a signed push: %d %s", w.Code, w.Body)
	}
	// A new secret stops the old one working.
	var rot hookView
	json.Unmarshal(do(h, "POST", fmt.Sprintf("/api/apps/%d/hook/secret", a.ID), `{}`, cookie).Body.Bytes(), &rot)
	if rot.Secret == "" || rot.Secret == hv.Secret || rot.Path != hv.Path {
		t.Fatalf("rotate the secret: %+v", rot)
	}
	if w := push(other, gh(map[string]string{"X-Hub-Signature-256": sign(other, hv.Secret)})); w.Code != http.StatusUnauthorized {
		t.Fatalf("the old signing secret still works: %d", w.Code)
	}
}

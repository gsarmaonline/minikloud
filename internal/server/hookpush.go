package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"minikloud/internal/deploy"
)

// maxPushBody is the most of a push's payload minikloud reads. GitHub's own
// limit is 25 MB, but what is read from it is a few hundred bytes at the start.
const maxPushBody = 10 << 20

var zeroCommit = strings.Repeat("0", 40)

// parsePush reads what a Git host sent on a push. It returns a nil push for a
// sender it does not recognise (a hand-made curl, another host): that deploys
// as before, with nothing to filter on. ignore is set for a recognised event
// that is not a push to deploy (a ping, a deleted branch).
func parsePush(h http.Header, body []byte) (push *deploy.Push, ignore string, err error) {
	switch {
	case h.Get("X-GitHub-Event") != "" || h.Get("X-Gitea-Event") != "" || h.Get("X-Forgejo-Event") != "":
		event := firstNonEmpty(h.Get("X-GitHub-Event"), h.Get("X-Gitea-Event"), h.Get("X-Forgejo-Event"))
		if event == "ping" {
			return nil, "ping: the webhook is set up", nil
		}
		if event != "push" {
			return nil, fmt.Sprintf("a %q event is not a push", event), nil
		}
		var p struct {
			Ref        string `json:"ref"`
			After      string `json:"after"`
			Deleted    bool   `json:"deleted"`
			Repository struct {
				CloneURL      string `json:"clone_url"`
				HTMLURL       string `json:"html_url"`
				SSHURL        string `json:"ssh_url"`
				GitURL        string `json:"git_url"`
				DefaultBranch string `json:"default_branch"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, "", errors.New("the push payload is not JSON")
		}
		if p.Deleted {
			return nil, "a branch or tag was deleted", nil
		}
		return pushOf(p.Ref, p.After, p.Repository.DefaultBranch,
			p.Repository.CloneURL, p.Repository.HTMLURL, p.Repository.SSHURL, p.Repository.GitURL)

	case h.Get("X-Gitlab-Event") != "":
		event := h.Get("X-Gitlab-Event")
		if event != "Push Hook" && event != "Tag Push Hook" {
			return nil, fmt.Sprintf("a %q event is not a push", event), nil
		}
		var p struct {
			Ref         string `json:"ref"`
			After       string `json:"after"`
			CheckoutSHA string `json:"checkout_sha"`
			Project     struct {
				HTTPURL       string `json:"git_http_url"`
				SSHURL        string `json:"git_ssh_url"`
				WebURL        string `json:"web_url"`
				DefaultBranch string `json:"default_branch"`
			} `json:"project"`
			Repository struct {
				Homepage string `json:"homepage"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, "", errors.New("the push payload is not JSON")
		}
		after := firstNonEmpty(p.CheckoutSHA, p.After)
		return pushOf(p.Ref, after, p.Project.DefaultBranch,
			p.Project.HTTPURL, p.Project.SSHURL, p.Project.WebURL, p.Repository.Homepage)
	}
	return nil, "", nil
}

func pushOf(ref, after, defaultBranch string, repos ...string) (*deploy.Push, string, error) {
	if after == "" || after == zeroCommit {
		return nil, "a branch or tag was deleted", nil
	}
	p := &deploy.Push{Commit: after, DefaultBranch: defaultBranch}
	for _, r := range repos {
		if r != "" {
			p.Repos = append(p.Repos, r)
		}
	}
	switch {
	case strings.HasPrefix(ref, "refs/heads/"):
		p.Branch = strings.TrimPrefix(ref, "refs/heads/")
	case strings.HasPrefix(ref, "refs/tags/"):
		p.Tag = strings.TrimPrefix(ref, "refs/tags/")
	default:
		return nil, fmt.Sprintf("%q is not a branch or a tag", ref), nil
	}
	return p, "", nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// checkSignature verifies a push against the app's signing secret, in the form
// the sending host uses: GitHub (and newer Gitea and Forgejo) send an HMAC-SHA256
// of the body, older Gitea an unprefixed one, and GitLab sends the secret itself.
// signed is false when the push carries no signature at all; an error means it
// carries one that is wrong.
func checkSignature(h http.Header, body []byte, secret string) (signed bool, err error) {
	mac := func() []byte {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		return m.Sum(nil)
	}
	if sig := h.Get("X-Hub-Signature-256"); sig != "" {
		got, derr := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
		if derr != nil || !hmac.Equal(got, mac()) {
			return true, errors.New("the signature does not match the signing secret")
		}
		return true, nil
	}
	if sig := firstNonEmpty(h.Get("X-Gitea-Signature"), h.Get("X-Forgejo-Signature")); sig != "" {
		got, derr := hex.DecodeString(sig)
		if derr != nil || !hmac.Equal(got, mac()) {
			return true, errors.New("the signature does not match the signing secret")
		}
		return true, nil
	}
	if tok := h.Get("X-Gitlab-Token"); tok != "" {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) != 1 {
			return true, errors.New("the secret token does not match the signing secret")
		}
		return true, nil
	}
	return false, nil
}

// hookSecret returns the signing secret of an app, making one the first time.
func (s *Server) hookSecret(ctx context.Context, appID int64) (string, error) {
	h, err := s.store.HookSigning(ctx, appID)
	if err != nil {
		return "", err
	}
	if len(h.SecretSealed) > 0 {
		plain, err := s.box.Open(h.SecretSealed)
		return string(plain), err
	}
	return s.rotateHookSecret(ctx, appID)
}

func (s *Server) rotateHookSecret(ctx context.Context, appID int64) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(b)
	sealed, err := s.box.Seal([]byte(secret))
	if err != nil {
		return "", err
	}
	return secret, s.store.SetHookSecret(ctx, appID, sealed)
}

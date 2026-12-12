package deploy

import (
	"errors"
	"strings"
	"testing"

	"minikloud/internal/spec"
)

func TestNormalizeRepo(t *testing.T) {
	same := []string{
		"https://github.com/Acme/Shop.git", "https://github.com/acme/shop", "git@github.com:acme/shop.git",
		"ssh://git@github.com/acme/shop", "github.com/acme/shop/", "https://user:tok@github.com/acme/shop.git",
	}
	for _, u := range same {
		if got := NormalizeRepo(u); got != "github.com/acme/shop" {
			t.Errorf("NormalizeRepo(%q) = %q", u, got)
		}
	}
	if NormalizeRepo("https://github.com/acme/shop2") == "github.com/acme/shop" {
		t.Error("two repositories are one")
	}
}

func followSpec(t *testing.T, repo, ref string) spec.Spec {
	t.Helper()
	y := "name: shop\nservices:\n  web:\n    port: 80\n    build:\n      repo: " + repo + "\n"
	if ref != "" {
		y += "      ref: " + ref + "\n"
	}
	s, err := spec.Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const sha = "0123456789abcdef0123456789abcdef01234567"

func TestOnlyThePushedBranchDeploys(t *testing.T) {
	repos := []string{"https://github.com/acme/shop.git", "https://github.com/acme/shop"}
	cases := []struct {
		name string
		ref  string
		push Push
		want string // "" deploys, otherwise a part of the reason
	}{
		{"its branch", "staging", Push{Repos: repos, Branch: "staging", Commit: sha}, ""},
		{"another branch", "staging", Push{Repos: repos, Branch: "feature-x", Commit: sha}, "it builds staging, and feature-x was pushed"},
		{"the default branch", "", Push{Repos: repos, Branch: "main", DefaultBranch: "main", Commit: sha}, ""},
		{"not the default branch", "", Push{Repos: repos, Branch: "dev", DefaultBranch: "main", Commit: sha}, "default branch (main)"},
		{"default branch unknown", "", Push{Repos: repos, Branch: "dev", Commit: sha}, ""},
		{"a tag it builds", "v1.2", Push{Repos: repos, Tag: "v1.2", Commit: sha}, ""},
		{"a tag it does not", "v1.2", Push{Repos: repos, Tag: "v1.3", Commit: sha}, "v1.3 was pushed"},
		{"a tag, default branch built", "", Push{Repos: repos, Tag: "v1", Commit: sha}, "a tag was pushed"},
		{"a fixed commit", sha, Push{Repos: repos, Branch: "main", Commit: sha}, "fixed commit"},
		{"another repository", "staging", Push{Repos: []string{"https://github.com/acme/other.git"}, Branch: "staging", Commit: sha}, "another repository"},
		{"refs/heads form", "refs/heads/staging", Push{Repos: repos, Branch: "staging", Commit: sha}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := forPush(followSpec(t, "https://github.com/acme/shop", c.ref), &c.push)
			if c.want == "" {
				if err != nil {
					t.Fatalf("not deployed: %v", err)
				}
				return
			}
			var ig *Ignored
			if !errors.As(err, &ig) || !strings.Contains(ig.Reason, c.want) {
				t.Fatalf("got %v, want an ignored push mentioning %q", err, c.want)
			}
		})
	}
}

func TestThePushedCommitIsWhatIsBuilt(t *testing.T) {
	s := followSpec(t, "https://github.com/acme/shop", "staging")
	got, err := forPush(s, &Push{Branch: "staging", Commit: sha})
	if err != nil {
		t.Fatal(err)
	}
	if ref := got.Services["web"].Build.Ref; ref != sha {
		t.Fatalf("builds %q, want the pushed commit", ref)
	}
	// The spec the app stores is not changed by a push.
	if s.Services["web"].Build.Ref != "staging" {
		t.Fatal("a push rewrote the app's own spec")
	}
	// Nothing known about the push: it is deployed as the spec says.
	plain, err := forPush(s, nil)
	if err != nil || plain.Services["web"].Build.Ref != "staging" {
		t.Fatalf("an unrecognised sender: %v", err)
	}
}

func TestOnlyServicesThatFollowThePushBuildItsCommit(t *testing.T) {
	s, err := spec.Parse([]byte(`name: shop
services:
  web:
    port: 80
    build: {repo: "https://github.com/acme/shop", ref: main}
  worker:
    build: {repo: "https://github.com/acme/shop", ref: release}
`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := forPush(s, &Push{Branch: "main", Commit: sha})
	if err != nil {
		t.Fatal(err)
	}
	if got.Services["web"].Build.Ref != sha || got.Services["worker"].Build.Ref != "release" {
		t.Fatalf("web %q worker %q", got.Services["web"].Build.Ref, got.Services["worker"].Build.Ref)
	}
}

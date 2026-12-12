package deploy

import (
	"fmt"
	"regexp"
	"strings"

	"minikloud/internal/spec"
)

// Push is what a Git host said about a push: which repository, which branch or
// tag, and which commit it ended on. Anything the host did not say is empty,
// and is then not used to turn the push down.
type Push struct {
	// Repos are the addresses the host gave for the repository.
	Repos []string
	// Branch or Tag is what was pushed. One of them is set.
	Branch, Tag string
	// Commit is the commit the branch or tag now points to.
	Commit string
	// DefaultBranch is the repository's default branch.
	DefaultBranch string
}

// Ignored is returned for a push that has nothing to do with the app: another
// branch, another repository, a deleted branch. It is not a failure.
type Ignored struct{ Reason string }

func (i *Ignored) Error() string { return i.Reason }

var commitRef = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// NormalizeRepo makes the different spellings of a repository address
// comparable: https://github.com/a/b.git, git@github.com:a/b and
// github.com/a/b are the same repository.
func NormalizeRepo(u string) string {
	u = strings.ToLower(strings.TrimSpace(u))
	for _, p := range []string{"https://", "http://", "ssh://", "git://"} {
		u = strings.TrimPrefix(u, p)
	}
	if rest, ok := strings.CutPrefix(u, "git@"); ok {
		u = strings.Replace(rest, ":", "/", 1)
	}
	// Credentials in a URL are not part of the repository.
	if i := strings.LastIndex(u, "@"); i >= 0 && i < strings.Index(u+"/", "/") {
		u = u[i+1:]
	}
	u = strings.TrimSuffix(strings.TrimRight(u, "/"), ".git")
	return strings.TrimPrefix(u, "www.")
}

func (p Push) sameRepo(repo string) bool {
	if len(p.Repos) == 0 {
		return true
	}
	want := NormalizeRepo(repo)
	for _, r := range p.Repos {
		if NormalizeRepo(r) == want {
			return true
		}
	}
	return false
}

// wants reports whether a build follows what was pushed, and why not.
func (p Push) wants(b *spec.Build) (bool, string) {
	if !p.sameRepo(b.Repo) {
		return false, "the push is to another repository"
	}
	ref := strings.TrimPrefix(strings.TrimPrefix(b.Ref, "refs/heads/"), "refs/tags/")
	switch {
	case commitRef.MatchString(b.Ref):
		return false, "it builds a fixed commit, which a push does not move"
	case b.Ref == "":
		// The default branch.
		if p.Branch == "" {
			return false, "it builds the default branch, and a tag was pushed"
		}
		if p.DefaultBranch != "" && p.Branch != p.DefaultBranch {
			return false, fmt.Sprintf("it builds the default branch (%s), and %s was pushed", p.DefaultBranch, p.Branch)
		}
		return true, ""
	case ref == p.Branch || ref == p.Tag:
		return true, ""
	}
	pushed := p.Branch
	if pushed == "" {
		pushed = p.Tag
	}
	return false, fmt.Sprintf("it builds %s, and %s was pushed", ref, pushed)
}

// forPush returns the spec to deploy for a push: the services that follow what
// was pushed build exactly the commit that was pushed, not whatever the branch
// has moved to by the time the build starts. A push that no service follows is
// Ignored.
func forPush(s spec.Spec, p *Push) (spec.Spec, error) {
	if p == nil {
		return s, nil
	}
	var why []string
	matched := false
	services := make(map[string]spec.Service, len(s.Services))
	for name, svc := range s.Services {
		if svc.Build != nil {
			ok, reason := p.wants(svc.Build)
			if ok {
				matched = true
				if p.Commit != "" {
					b := *svc.Build
					b.Ref = p.Commit
					svc.Build = &b
				}
			} else {
				why = append(why, reason)
			}
		}
		services[name] = svc
	}
	if !matched {
		if len(why) == 0 {
			return s, &Ignored{Reason: "no service of this app builds from Git"}
		}
		return s, &Ignored{Reason: "nothing to deploy: " + why[0]}
	}
	s.Services = services
	return s, nil
}

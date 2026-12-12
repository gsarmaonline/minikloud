package gitsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var branchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,100}$`)

// checkRepoURL accepts only http(s) URLs without credentials: the token has
// its own field, and other transports (ext::, file://) can run commands.
func checkRepoURL(raw string, allowLocal bool) error {
	if allowLocal && strings.HasPrefix(raw, "file://") {
		return nil
	}
	if strings.HasPrefix(raw, "forgejo://") {
		_, _, err := parseForge(raw)
		return err
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("the repository is an http(s) URL, such as https://github.com/acme/config.git, or one in a cluster's Forgejo: forgejo://<cluster id>/<owner>/<name>")
	}
	if u.User != nil {
		return errors.New("leave the credentials out of the URL: enter the access token in its own field")
	}
	return nil
}

// repo is a local clone of the sync repository, used by one run at a time.
type repo struct {
	dir        string
	url        string
	branch     string
	token      string
	allowLocal bool
}

func (r *repo) env() []string {
	proto := "http:https"
	if r.allowLocal {
		proto += ":file"
	}
	env := append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL="+proto,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"LC_ALL=C",
	)
	if r.token != "" {
		// In the environment, not on the command line, so ps does not show it.
		auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + r.token))
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic "+auth)
	}
	return env
}

func (r *repo) git(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.dir
	cmd.Env = r.env()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		if r.token != "" {
			msg = strings.ReplaceAll(msg, r.token, "***")
		}
		if errors.Is(err, exec.ErrNotFound) {
			msg = "git is not installed on the minikloud host"
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// sync makes the working tree the head of the branch, and returns its commit.
// An empty repository, or one without the branch, has no head: it returns "".
func (r *repo) sync(ctx context.Context) (head string, err error) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".git")); err != nil {
		if _, err := r.git(ctx, "init", "-q"); err != nil {
			return "", err
		}
	}
	if _, err := r.git(ctx, "remote", "set-url", "origin", r.url); err != nil {
		if _, err := r.git(ctx, "remote", "add", "origin", r.url); err != nil {
			return "", err
		}
	}
	remote, err := r.git(ctx, "ls-remote", "--heads", "origin", "refs/heads/"+r.branch)
	if err != nil {
		return "", err
	}
	if remote == "" {
		// Nothing to start from: begin an empty branch.
		if _, err := r.git(ctx, "symbolic-ref", "HEAD", "refs/heads/"+r.branch); err != nil {
			return "", err
		}
		_, _ = r.git(ctx, "rm", "-rfq", "--cached", ".")
		return "", r.clean()
	}
	if _, err := r.git(ctx, "fetch", "-q", "origin", "+refs/heads/"+r.branch+":refs/remotes/origin/"+r.branch); err != nil {
		return "", err
	}
	if _, err := r.git(ctx, "checkout", "-q", "-f", "-B", r.branch, "origin/"+r.branch); err != nil {
		return "", err
	}
	if _, err := r.git(ctx, "clean", "-fdq"); err != nil {
		return "", err
	}
	return r.git(ctx, "rev-parse", "HEAD")
}

// clean removes everything but .git from the working tree.
func (r *repo) clean() error {
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(r.dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// commitAll commits the working tree and pushes it. changed is false when
// there was nothing to commit.
func (r *repo) commitAll(ctx context.Context, msg string) (commit string, changed bool, err error) {
	if _, err := r.git(ctx, "add", "-A"); err != nil {
		return "", false, err
	}
	st, err := r.git(ctx, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	if st == "" {
		head, _ := r.git(ctx, "rev-parse", "HEAD")
		return head, false, nil
	}
	if _, err := r.git(ctx, "-c", "user.name=minikloud", "-c", "user.email=minikloud@localhost", "commit", "-q", "-m", msg); err != nil {
		return "", false, err
	}
	if _, err := r.git(ctx, "push", "-q", "origin", "HEAD:refs/heads/"+r.branch); err != nil {
		return "", false, err
	}
	head, err := r.git(ctx, "rev-parse", "HEAD")
	return head, true, err
}

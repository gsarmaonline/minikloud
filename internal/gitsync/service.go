// Package gitsync keeps a Git repository and minikloud's configuration the
// same, in one direction at a time.
//
// In export mode minikloud writes the repository: a backup that also shows
// every change as a commit. In sync mode the repository is the source: what
// is committed is applied, after the whole tree has been checked, and changes
// made in minikloud to the apps it holds are refused.
package gitsync

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"minikloud/internal/deploy"
	"minikloud/internal/platform"
	"minikloud/internal/secrets"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// ErrInvalid is a setting or a repository that cannot be used; the message is
// for the user.
var ErrInvalid = errors.New("invalid")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

type Service struct {
	st     *store.Store
	de     *deploy.Engine
	pe     *platform.Engine
	box    *secrets.Box
	dir    string
	check  func(context.Context, spec.Spec) (spec.Spec, error)
	logger *slog.Logger

	forgeDial  ForgeDial
	forgeMu    sync.Mutex
	forgePorts map[int64]int

	mu         sync.Mutex
	wake       chan struct{}
	allowLocal bool
}

// New returns the service. dir is where the working copy of the repository
// lives; check validates the resources of a spec the way the API does.
func New(st *store.Store, de *deploy.Engine, pe *platform.Engine, box *secrets.Box, dir string,
	check func(context.Context, spec.Spec) (spec.Spec, error), logger *slog.Logger) *Service {
	if check == nil {
		check = func(_ context.Context, s spec.Spec) (spec.Spec, error) { return s, nil }
	}
	return &Service{st: st, de: de, pe: pe, box: box, dir: dir, check: check, logger: logger, wake: make(chan struct{}, 1)}
}

// WithCheck sets how the resources of a spec are validated.
func (s *Service) WithCheck(check func(context.Context, spec.Spec) (spec.Spec, error)) *Service {
	s.check = check
	return s
}

// Config is the settings as the API shows them. Secrets are not included.
type Config struct {
	Repo       string     `json:"repo"`
	Branch     string     `json:"branch"`
	Mode       string     `json:"mode"`
	Prune      bool       `json:"prune"`
	HasToken   bool       `json:"has_token"`
	HookPath   string     `json:"hook_path,omitempty"`
	HookSecret string     `json:"hook_secret,omitempty"`
	LastCommit string     `json:"last_commit,omitempty"`
	LastRun    *time.Time `json:"last_run,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	Report     *Report    `json:"report,omitempty"`
}

// Report is what a run did.
type Report struct {
	Mode   string `json:"mode"`
	Commit string `json:"commit,omitempty"`
	// Changed is true when an export made a commit.
	Changed bool     `json:"changed,omitempty"`
	Items   []Item   `json:"items"`
	Skipped []string `json:"skipped,omitempty"`
	// Error is why nothing was applied.
	Error string `json:"error,omitempty"`
}

func (s *Service) Config(ctx context.Context) (Config, error) {
	g, err := s.st.GitSync(ctx)
	if err != nil {
		return Config{}, err
	}
	c := Config{Repo: g.Repo, Branch: g.Branch, Mode: g.Mode, Prune: g.Prune, HasToken: len(g.Token) > 0,
		LastCommit: g.LastCommit, LastRun: g.LastRun, LastError: g.LastError}
	if len(g.Report) > 0 {
		var r Report
		if json.Unmarshal(g.Report, &r) == nil {
			c.Report = &r
		}
	}
	return c, nil
}

// Settings is what the admin sets. A nil Token keeps the saved one; an empty
// one removes it.
type Settings struct {
	Repo   string
	Branch string
	Mode   string
	// Prune deletes an app that was removed from the repository.
	Prune bool
	Token *string
}

func (s *Service) Save(ctx context.Context, in Settings) error {
	in.Repo = strings.TrimSpace(in.Repo)
	in.Branch = strings.TrimSpace(in.Branch)
	if in.Branch == "" {
		in.Branch = "main"
	}
	switch in.Mode {
	case store.GitSyncOff, store.GitSyncExport, store.GitSyncSync:
	default:
		return invalid("the mode is off, export or sync")
	}
	if in.Repo != "" {
		if err := checkRepoURL(in.Repo, s.allowLocal); err != nil {
			return invalid("%v", err)
		}
	} else if in.Mode != store.GitSyncOff {
		return invalid("enter the repository")
	}
	if !branchRe.MatchString(in.Branch) || strings.Contains(in.Branch, "..") {
		return invalid("the branch name is not valid")
	}
	var sealed []byte
	if in.Token != nil {
		sealed = []byte{}
		if t := strings.TrimSpace(*in.Token); t != "" {
			b, err := s.box.Seal([]byte(t))
			if err != nil {
				return err
			}
			sealed = b
		}
	}
	return s.st.SetGitSync(ctx, in.Repo, in.Branch, in.Mode, in.Prune && in.Mode == store.GitSyncSync, sealed)
}

// HookSecret returns the secret that goes in the webhook URL, making one the
// first time.
func (s *Service) HookSecret(ctx context.Context) (string, error) {
	g, err := s.st.GitSync(ctx)
	if err != nil {
		return "", err
	}
	if len(g.HookSecret) > 0 {
		b, err := s.box.Open(g.HookSecret)
		return string(b), err
	}
	return s.RotateHookSecret(ctx)
}

func (s *Service) RotateHookSecret(ctx context.Context) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(b)
	sealed, err := s.box.Seal([]byte(secret))
	if err != nil {
		return "", err
	}
	return secret, s.st.SetGitSyncHookSecret(ctx, sealed)
}

// CheckHook reports whether token is the webhook secret.
func (s *Service) CheckHook(ctx context.Context, token string) (secret string, ok bool) {
	secret, err := s.HookSecret(ctx)
	if err != nil {
		return "", false
	}
	return secret, subtle.ConstantTimeCompare([]byte(secret), []byte(token)) == 1
}

// Trigger asks the loop to run now, for example after a push.
func (s *Service) Trigger() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Managed says whether the repository declares an app, and where. While it
// does, and sync is on, the app is changed in the repository.
func (s *Service) Managed(ctx context.Context, app string) (path string, ok bool) {
	g, err := s.st.GitSync(ctx)
	if err != nil || g.Mode != store.GitSyncSync || len(g.Report) == 0 {
		return "", false
	}
	var r Report
	if json.Unmarshal(g.Report, &r) != nil || r.Mode != store.GitSyncSync {
		return "", false
	}
	for _, it := range r.Items {
		if it.Kind == "app" && it.Name == app && it.Path != "" && it.Action != ActionInvalid && it.Action != ActionOrphan {
			return it.Path, true
		}
	}
	return "", false
}

// Run runs the saved mode every interval and whenever it is triggered.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	s.Trigger()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		g, err := s.st.GitSync(ctx)
		if err != nil {
			s.logger.Error("git sync: read settings", "err", err)
			continue
		}
		switch g.Mode {
		case store.GitSyncExport:
			_, err = s.Export(ctx)
		case store.GitSyncSync:
			_, err = s.Apply(ctx)
		}
		if err != nil {
			s.logger.Warn("git sync", "mode", g.Mode, "err", err)
		}
	}
}

// open syncs the working copy to the head of the branch.
func (s *Service) open(ctx context.Context) (*repo, store.GitSync, string, error) {
	g, err := s.st.GitSync(ctx)
	if err != nil {
		return nil, g, "", err
	}
	if g.Repo == "" {
		return nil, g, "", invalid("set the repository first")
	}
	if err := checkRepoURL(g.Repo, s.allowLocal); err != nil {
		return nil, g, "", invalid("%v", err)
	}
	remote := g.Repo
	if strings.HasPrefix(remote, "forgejo://") {
		if remote, err = s.forgeURL(remote); err != nil {
			return nil, g, "", invalid("%v", err)
		}
	}
	r := &repo{dir: filepath.Join(s.dir, "repo"), url: remote, branch: g.Branch, allowLocal: s.allowLocal}
	if len(g.Token) > 0 {
		b, err := s.box.Open(g.Token)
		if err != nil {
			return nil, g, "", err
		}
		r.token = string(b)
	}
	head, err := r.sync(ctx)
	return r, g, head, err
}

func (s *Service) record(ctx context.Context, commit string, rep Report, runErr error) {
	b, _ := json.Marshal(rep)
	msg := ""
	if runErr != nil {
		msg = runErr.Error()
	}
	if err := s.st.RecordGitSyncRun(ctx, commit, msg, b); err != nil {
		s.logger.Error("git sync: record run", "err", err)
	}
}

// Export writes minikloud's configuration to the repository, as one commit
// when anything changed. Changes made to the repository by hand are replaced.
func (s *Service) Export(ctx context.Context) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := Report{Mode: store.GitSyncExport, Items: []Item{}}
	r, _, _, err := s.open(ctx)
	if err != nil {
		s.record(ctx, "", rep, err)
		return rep, err
	}
	files, skipped, err := s.snapshot(ctx)
	if err != nil {
		s.record(ctx, "", rep, err)
		return rep, err
	}
	rep.Skipped = skipped
	if err := writeTree(r.dir, files); err != nil {
		s.record(ctx, "", rep, err)
		return rep, err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	commit, changed, err := r.commitAll(ctx, fmt.Sprintf("minikloud: export %d files", len(paths)))
	rep.Commit, rep.Changed = commit, changed
	for _, p := range paths {
		rep.Items = append(rep.Items, Item{Kind: kindOf(p), Path: p, Action: ActionUnchanged})
	}
	s.record(ctx, commit, rep, err)
	return rep, err
}

func kindOf(p string) string {
	if strings.HasSuffix(p, "/cluster.yaml") {
		return "cluster"
	}
	return "app"
}

// Plan shows what applying the repository would change. It changes nothing.
func (s *Service) Plan(ctx context.Context) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := Report{Mode: store.GitSyncSync, Items: []Item{}}
	_, g, head, err := s.open(ctx)
	if err != nil {
		return rep, err
	}
	rep.Commit = head
	if g.Mode == store.GitSyncExport {
		return rep, invalid("the repository is being written by minikloud; switch to sync to apply it")
	}
	items, err := s.plan(ctx, filepath.Join(s.dir, "repo"))
	rep.Items = items
	return rep, err
}

// Apply applies the repository. The whole tree is checked first: if any file
// is wrong, nothing is changed.
func (s *Service) Apply(ctx context.Context) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := Report{Mode: store.GitSyncSync, Items: []Item{}}
	_, _, head, err := s.open(ctx)
	if err != nil {
		s.record(ctx, "", rep, err)
		return rep, err
	}
	rep.Commit = head
	if head == "" {
		err := invalid("the branch has no commits yet")
		s.record(ctx, "", rep, err)
		return rep, err
	}
	items, err := s.plan(ctx, filepath.Join(s.dir, "repo"))
	if err != nil {
		s.record(ctx, "", rep, err)
		return rep, err
	}
	rep.Items = items
	if _, bad := summary(items); bad > 0 {
		rep.Error = "nothing was applied: " + describe(items)
		err := errors.New(rep.Error)
		s.record(ctx, "", rep, err)
		return rep, err
	}
	var failed int
	for i := range rep.Items {
		it := &rep.Items[i]
		if !it.changes() {
			continue
		}
		if err := s.applyItem(ctx, it); err != nil {
			it.Error = err.Error()
			failed++
			continue
		}
		it.Applied = true
	}
	var runErr error
	if failed > 0 {
		runErr = fmt.Errorf("%d of %d changes failed; they are tried again on the next run", failed, countChanges(rep.Items))
	}
	// A commit counts as applied only when every change was.
	commit := head
	if failed > 0 {
		commit = ""
	}
	s.record(ctx, commit, rep, runErr)
	return rep, runErr
}

func countChanges(items []Item) int {
	n, _ := summary(items)
	return n
}

func (s *Service) applyItem(ctx context.Context, it *Item) error {
	if it.Kind == "cluster" {
		return s.applyCluster(ctx, it)
	}
	if it.Action == ActionDelete {
		app, err := s.st.App(ctx, it.appID)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
		defer cancel()
		return s.de.RemoveWith(ctx, app, false)
	}
	var app store.App
	var err error
	if it.Action == ActionDeploy {
		app.ID = it.appID
	} else if it.Action == ActionCreate {
		app, err = s.de.Create(ctx, it.clusterID, it.sp)
		if err != nil {
			return err
		}
	} else {
		app, err = s.st.App(ctx, it.appID)
		if err != nil {
			return err
		}
		if app.Status == store.AppDeploying {
			return errors.New("the app is being deployed; this is applied on the next run")
		}
		if err := s.de.Update(ctx, app, it.sp); err != nil {
			return err
		}
	}
	job, err := s.de.Deploy(ctx, app.ID)
	if err != nil {
		it.Pending = true
		return fmt.Errorf("saved, but not deployed: %w", err)
	}
	it.JobID, it.Pending = job.ID, false
	return nil
}

func (s *Service) applyCluster(ctx context.Context, it *Item) error {
	cf := it.cf
	if it.kind == store.KindKubeconfig {
		return s.st.SetClusterIssuer(ctx, it.clusterID, cf.Issuer)
	}
	if err := s.pe.SetAddons(ctx, it.clusterID, cf.Addons); err != nil {
		return err
	}
	var email string
	var staging bool
	if cf.TLS != nil {
		email, staging = cf.TLS.Email, cf.TLS.Staging
	}
	return s.st.SetClusterTLS(ctx, it.clusterID, email, staging && email != "")
}

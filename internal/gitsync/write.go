package gitsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"minikloud/internal/deploy"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// While sync is on, a change made in minikloud is committed to the repository
// first, so the repository stays the place changes are made and the next run
// does not undo them. These functions do that under the same lock as a run,
// from the head of the branch.

// ErrConflict is a change that cannot be made because the repository moved or
// holds changes that are not applied yet. The message is for the user.
var ErrConflict = errors.New("conflict")

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// PushError is a failure to write to the repository.
type PushError struct{ Err error }

func (e *PushError) Error() string { return "could not write to the repository: " + e.Err.Error() }
func (e *PushError) Unwrap() error { return e.Err }

// Active is true while the repository is the source: changes go through it.
func (s *Service) Active(ctx context.Context) bool {
	g, err := s.st.GitSync(ctx)
	return err == nil && g.Mode == store.GitSyncSync && g.Repo != ""
}

// writable opens the repository for a change to something on a cluster.
func (s *Service) writable(ctx context.Context, clusterID int64) (r *repo, head, cluster string, err error) {
	r, _, head, err = s.open(ctx)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			return nil, "", "", err
		}
		return nil, "", "", &PushError{err}
	}
	if head == "" {
		return nil, "", "", invalid("the branch has no commits yet: export to it first, or turn sync off")
	}
	c, err := s.st.Cluster(ctx, clusterID)
	if err != nil {
		return nil, "", "", err
	}
	if !nameRe.MatchString(c.Name) {
		return nil, "", "", invalid("the cluster name %q cannot be a directory name", c.Name)
	}
	return r, head, c.Name, nil
}

// unapplied refuses a change to a file the repository holds in a form that has
// not been applied: the change would overwrite it.
func (s *Service) unapplied(ctx context.Context, r *repo, p string) error {
	items, err := s.plan(ctx, r.dir)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Path == p && (it.changes() || it.Action == ActionInvalid) {
			return conflict("the repository has changes to %s that are not applied yet; apply them first, in Settings", p)
		}
	}
	return nil
}

func (s *Service) push(ctx context.Context, r *repo, msg string) (string, error) {
	commit, _, err := r.commitAll(ctx, msg)
	if err != nil {
		return "", &PushError{err}
	}
	return commit, nil
}

func writeFile(r *repo, p string, data []byte) error {
	full := filepath.Join(r.dir, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, data, 0o644)
}

func exists(r *repo, p string) bool {
	_, err := os.Stat(filepath.Join(r.dir, filepath.FromSlash(p)))
	return err == nil
}

// EditApp commits a changed spec of an app, then runs then, which saves it in
// minikloud. An app the repository does not declare is only saved. base is the commit the editor was shown;
// if the app's file changed in the repository since, the edit is refused.
func (s *Service) EditApp(ctx context.Context, app store.App, sp spec.Spec, base string, then func(context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sp.Name != app.Name {
		return invalid("the name of an app cannot change")
	}
	r, head, cluster, err := s.writable(ctx, app.ClusterID)
	if err != nil {
		return err
	}
	p := appPath(cluster, app.Name)
	if !exists(r, p) {
		// The repository does not declare it: nothing to keep in step.
		return then(ctx)
	}
	if err := s.unapplied(ctx, r, p); err != nil {
		return err
	}
	if base != "" && base != head {
		changed, err := r.git(ctx, "diff", "--name-only", base, head, "--", p)
		if err != nil || changed != "" {
			return conflict("%s was changed in the repository after you opened it; reload the page and edit again", p)
		}
	}
	prev, err := s.de.RawSpec(app)
	if err != nil {
		return err
	}
	next, err := deploy.Prepare(deploy.MergeSecrets(prev, sp))
	if err != nil {
		return err
	}
	pub, err := spec.MarshalPublic(next)
	if err != nil {
		return err
	}
	if err := writeFile(r, p, append([]byte(header), pub...)); err != nil {
		return err
	}
	commit, err := s.push(ctx, r, "minikloud: edit app "+app.Name)
	if err != nil {
		return err
	}
	if err := then(ctx); err != nil {
		return err
	}
	return s.st.SetGitSyncCommit(ctx, commit)
}

// CreateApp commits a new app to the repository, then runs then, which makes
// it in minikloud.
func (s *Service) CreateApp(ctx context.Context, clusterID int64, sp spec.Spec, then func(context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !nameRe.MatchString(sp.Name) {
		return invalid("the name %q cannot be a file name: use letters, digits, - and _", sp.Name)
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return err
	}
	for _, a := range apps {
		if a.Name == sp.Name {
			return conflict("an app with this name already exists")
		}
	}
	r, _, cluster, err := s.writable(ctx, clusterID)
	if err != nil {
		return err
	}
	p := appPath(cluster, sp.Name)
	if exists(r, p) {
		return conflict("the repository already has %s; apply the repository first", p)
	}
	next, err := deploy.Prepare(sp)
	if err != nil {
		return err
	}
	pub, err := spec.MarshalPublic(next)
	if err != nil {
		return err
	}
	if err := writeFile(r, p, append([]byte(header), pub...)); err != nil {
		return err
	}
	commit, err := s.push(ctx, r, "minikloud: add app "+sp.Name)
	if err != nil {
		return err
	}
	if err := then(ctx); err != nil {
		return err
	}
	s.editReport(ctx, func(rep *Report) {
		rep.Items = append(rep.Items, Item{Kind: "app", Cluster: cluster, Name: sp.Name, Path: p, Action: ActionUnchanged})
	})
	return s.st.SetGitSyncCommit(ctx, commit)
}

// DeleteApp removes the file of an app from the repository, then runs then,
// which deletes the app in minikloud.
func (s *Service) DeleteApp(ctx context.Context, app store.App, then func(context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if app.Status == store.AppDeploying {
		return &store.Precondition{Msg: "the app is being deployed; wait for that to finish"}
	}
	r, _, cluster, err := s.writable(ctx, app.ClusterID)
	if err != nil {
		return err
	}
	p := appPath(cluster, app.Name)
	var commit string
	if exists(r, p) {
		if err := os.Remove(filepath.Join(r.dir, filepath.FromSlash(p))); err != nil {
			return err
		}
		if commit, err = s.push(ctx, r, "minikloud: delete app "+app.Name); err != nil {
			return err
		}
	}
	if err := then(ctx); err != nil {
		return err
	}
	s.editReport(ctx, func(rep *Report) {
		kept := rep.Items[:0]
		for _, it := range rep.Items {
			if !(it.Kind == "app" && it.Name == app.Name) {
				kept = append(kept, it)
			}
		}
		rep.Items = kept
	})
	if commit != "" {
		return s.st.SetGitSyncCommit(ctx, commit)
	}
	return nil
}

// editReport changes the report of the last sync run, so it matches a change
// made in between.
func (s *Service) editReport(ctx context.Context, change func(*Report)) {
	g, err := s.st.GitSync(ctx)
	if err != nil {
		return
	}
	rep := Report{Mode: store.GitSyncSync, Items: []Item{}}
	if len(g.Report) > 0 {
		var old Report
		if json.Unmarshal(g.Report, &old) == nil && old.Mode == store.GitSyncSync {
			rep = old
		}
	}
	change(&rep)
	if b, err := json.Marshal(rep); err == nil {
		if err := s.st.SetGitSyncReport(ctx, b); err != nil {
			s.logger.Error("git sync: update report", "err", err)
		}
	}
}

// EditCluster runs then, which changes the add-ons or TLS of a cluster in
// minikloud, and commits the result to the cluster's file. If the repository
// cannot be written, the change is put back.
func (s *Service) EditCluster(ctx context.Context, clusterID int64, then func(context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, _, name, err := s.writable(ctx, clusterID)
	if err != nil {
		return err
	}
	p := clusterPath(name)
	if err := s.unapplied(ctx, r, p); err != nil {
		return err
	}
	before, err := s.st.Cluster(ctx, clusterID)
	if err != nil {
		return err
	}
	prev, err := s.currentCluster(ctx, before)
	if err != nil {
		return err
	}
	if err := then(ctx); err != nil {
		return err
	}
	err = func() error {
		after, err := s.st.Cluster(ctx, clusterID)
		if err != nil {
			return err
		}
		cur, err := s.currentCluster(ctx, after)
		if err != nil {
			return err
		}
		data, err := cur.marshal()
		if err != nil {
			return err
		}
		if err := writeFile(r, p, data); err != nil {
			return err
		}
		commit, err := s.push(ctx, r, "minikloud: change cluster "+name)
		if err != nil {
			return err
		}
		return s.st.SetGitSyncCommit(ctx, commit)
	}()
	if err == nil {
		return nil
	}
	// The repository is the source, so a change it does not hold would be
	// undone by the next run: undo it now, and say so.
	back := &Item{Kind: "cluster", clusterID: clusterID, kind: before.Kind, cf: &prev}
	if rerr := s.applyCluster(ctx, back); rerr != nil {
		s.logger.Error("git sync: put a cluster change back", "cluster", name, "err", rerr)
	}
	return err
}

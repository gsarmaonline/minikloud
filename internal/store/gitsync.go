package store

import (
	"context"
	"time"
)

// Git sync modes.
const (
	GitSyncOff    = "off"
	GitSyncExport = "export"
	GitSyncSync   = "sync"
)

// GitSync is the saved git sync settings and the outcome of its last run.
type GitSync struct {
	Repo   string
	Branch string
	Token  []byte // sealed
	Mode   string
	// Prune lets sync delete an app that was removed from the repository.
	Prune      bool
	HookSecret []byte // sealed
	LastCommit string
	LastRun    *time.Time
	LastError  string
	Report     []byte
}

func (s *Store) GitSync(ctx context.Context) (GitSync, error) {
	var g GitSync
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT repo, branch, token, mode, prune, hook_secret, last_commit, last_run, last_error, report FROM git_sync WHERE id = 1`).
		Scan(&g.Repo, &g.Branch, &g.Token, &g.Mode, &g.Prune, &g.HookSecret, &g.LastCommit, &at, &g.LastError, &g.Report)
	if at > 0 {
		t := time.Unix(at, 0)
		g.LastRun = &t
	}
	return g, err
}

// SetGitSync saves the settings. A nil token keeps the stored one.
func (s *Store) SetGitSync(ctx context.Context, repo, branch, mode string, prune bool, sealedToken []byte) error {
	if sealedToken == nil {
		_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET repo = ?, branch = ?, mode = ?, prune = ? WHERE id = 1`, repo, branch, mode, prune)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET repo = ?, branch = ?, mode = ?, prune = ?, token = ? WHERE id = 1`, repo, branch, mode, prune, sealedToken)
	return err
}

// SetGitSyncCommit records the commit the repository and minikloud agree on.
func (s *Store) SetGitSyncCommit(ctx context.Context, commit string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET last_commit = ? WHERE id = 1`, commit)
	return err
}

func (s *Store) SetGitSyncHookSecret(ctx context.Context, sealed []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET hook_secret = ? WHERE id = 1`, sealed)
	return err
}

// RecordGitSyncRun saves what a run did. An empty commit keeps the last one.
func (s *Store) RecordGitSyncRun(ctx context.Context, commit, errText string, report []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET last_commit = CASE WHEN ? = '' THEN last_commit ELSE ? END,
		last_run = ?, last_error = ?, report = ? WHERE id = 1`, commit, commit, time.Now().Unix(), errText, report)
	return err
}

// SetGitSyncReport replaces the report of the last run, without recording a run.
func (s *Store) SetGitSyncReport(ctx context.Context, report []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET report = ? WHERE id = 1`, report)
	return err
}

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
	Repo       string
	Branch     string
	Token      []byte // sealed
	Mode       string
	HookSecret []byte // sealed
	LastCommit string
	LastRun    *time.Time
	LastError  string
	Report     []byte
}

func (s *Store) GitSync(ctx context.Context) (GitSync, error) {
	var g GitSync
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT repo, branch, token, mode, hook_secret, last_commit, last_run, last_error, report FROM git_sync WHERE id = 1`).
		Scan(&g.Repo, &g.Branch, &g.Token, &g.Mode, &g.HookSecret, &g.LastCommit, &at, &g.LastError, &g.Report)
	if at > 0 {
		t := time.Unix(at, 0)
		g.LastRun = &t
	}
	return g, err
}

// SetGitSync saves the settings. A nil token keeps the stored one.
func (s *Store) SetGitSync(ctx context.Context, repo, branch, mode string, sealedToken []byte) error {
	if sealedToken == nil {
		_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET repo = ?, branch = ?, mode = ? WHERE id = 1`, repo, branch, mode)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE git_sync SET repo = ?, branch = ?, mode = ?, token = ? WHERE id = 1`, repo, branch, mode, sealedToken)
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

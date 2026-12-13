package store

import (
	"context"
	"time"
)

// Results of a restore test.
const (
	CheckOK      = "ok"
	CheckFailed  = "failed"
	CheckSkipped = "skipped"
)

// BackupCheck is the last restore test of one attachment of an app.
type BackupCheck struct {
	AppID      int64
	Attachment string
	File       string
	// Source is where the tested copy was: "local" on the cluster's volume, or
	// "offsite" in the bucket.
	Source    string
	Status    string
	Detail    string
	CheckedAt time.Time
}

// SetBackupCheck records a restore test, replacing the previous one.
func (s *Store) SetBackupCheck(ctx context.Context, c BackupCheck) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO backup_checks (app_id, attachment, file, source, status, detail, checked_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (app_id, attachment) DO UPDATE SET
		   file = excluded.file, source = excluded.source, status = excluded.status,
		   detail = excluded.detail, checked_at = excluded.checked_at`,
		c.AppID, c.Attachment, c.File, c.Source, c.Status, c.Detail, c.CheckedAt.Unix())
	return err
}

// BackupChecks lists the restore tests of an app, or of every app with appID 0.
func (s *Store) BackupChecks(ctx context.Context, appID int64) ([]BackupCheck, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT app_id, attachment, file, source, status, detail, checked_at FROM backup_checks
		  WHERE ? = 0 OR app_id = ? ORDER BY app_id, attachment`, appID, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupCheck
	for rows.Next() {
		var c BackupCheck
		var at int64
		if err := rows.Scan(&c.AppID, &c.Attachment, &c.File, &c.Source, &c.Status, &c.Detail, &at); err != nil {
			return nil, err
		}
		c.CheckedAt = time.Unix(at, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

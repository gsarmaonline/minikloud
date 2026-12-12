package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// Release triggers.
const (
	TriggerManual   = "manual"
	TriggerWebhook  = "webhook"
	TriggerRollback = "rollback"
	TriggerPromote  = "promote"
)

// KeepReleases is how many releases of an app are kept.
const KeepReleases = 10

// Release is one deploy of an app. Spec is sealed.
type Release struct {
	ID        int64
	AppID     int64
	Version   int
	JobID     *int64
	Spec      []byte
	Trigger   string
	CreatedAt time.Time
	// Status is the status of the deploy job: running, succeeded or failed.
	Status string
}

const releaseColumns = `r.id, r.app_id, r.version, r.job_id, r.spec, r.trigger, r.created_at, COALESCE(j.status, '')`

func scanRelease(row interface{ Scan(...any) error }) (Release, error) {
	var r Release
	var job sql.NullInt64
	var created int64
	if err := row.Scan(&r.ID, &r.AppID, &r.Version, &job, &r.Spec, &r.Trigger, &created, &r.Status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Release{}, ErrNotFound
		}
		return Release{}, err
	}
	if job.Valid {
		r.JobID = &job.Int64
	}
	r.CreatedAt = time.Unix(created, 0)
	return r, nil
}

// AddRelease records a deploy and forgets the releases beyond KeepReleases.
func (s *Store) AddRelease(ctx context.Context, appID, jobID int64, sealedSpec []byte, trigger string) (Release, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Release{}, err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM releases WHERE app_id = ?`, appID).Scan(&version); err != nil {
		return Release{}, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO releases (app_id, version, job_id, spec, trigger, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		appID, version, jobID, sealedSpec, trigger, time.Now().Unix())
	if err != nil {
		return Release{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Release{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM releases WHERE app_id = ? AND version <= ?`, appID, version-KeepReleases); err != nil {
		return Release{}, err
	}
	if err := tx.Commit(); err != nil {
		return Release{}, err
	}
	return s.Release(ctx, appID, id)
}

// Release returns one release of an app.
func (s *Store) Release(ctx context.Context, appID, id int64) (Release, error) {
	return scanRelease(s.db.QueryRowContext(ctx,
		`SELECT `+releaseColumns+` FROM releases r LEFT JOIN jobs j ON j.id = r.job_id WHERE r.app_id = ? AND r.id = ?`, appID, id))
}

// Releases lists the releases of an app, newest first.
func (s *Store) Releases(ctx context.Context, appID int64) ([]Release, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+releaseColumns+` FROM releases r LEFT JOIN jobs j ON j.id = r.job_id WHERE r.app_id = ? ORDER BY r.version DESC`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// HookToken returns the webhook secret of an app, making one the first time.
func (s *Store) HookToken(ctx context.Context, appID int64) (string, error) {
	var token string
	if err := s.db.QueryRowContext(ctx, `SELECT hook_token FROM apps WHERE id = ?`, appID).Scan(&token); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	if token != "" {
		return token, nil
	}
	return s.RotateHookToken(ctx, appID)
}

// RotateHookToken replaces the webhook secret, which stops the old URL.
func (s *Store) RotateHookToken(ctx context.Context, appID int64) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET hook_token = ? WHERE id = ?`, token, appID)
	if err := affected(res, err); err != nil {
		return "", err
	}
	return token, nil
}

// CheckHookToken reports whether token is the webhook secret of the app. An
// app that has no secret yet matches nothing.
func (s *Store) CheckHookToken(ctx context.Context, appID int64, token string) (bool, error) {
	var stored string
	if err := s.db.QueryRowContext(ctx, `SELECT hook_token FROM apps WHERE id = ?`, appID).Scan(&stored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return stored != "" && subtle.ConstantTimeCompare([]byte(stored), []byte(token)) == 1, nil
}

// SetReleaseJob points a release at the job that last deployed it.
func (s *Store) SetReleaseJob(ctx context.Context, id, jobID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE releases SET job_id = ? WHERE id = ?`, jobID, id)
	return affected(res, err)
}

// HookSigning is the signing setup of an app's push webhook.
type HookSigning struct {
	// SecretSealed is the sealed shared secret; nil until one is made.
	SecretSealed []byte
	// Required makes minikloud refuse a push that is not signed.
	Required bool
}

// HookSigning returns the signing setup of an app.
func (s *Store) HookSigning(ctx context.Context, appID int64) (HookSigning, error) {
	var h HookSigning
	var req int
	err := s.db.QueryRowContext(ctx, `SELECT hook_secret_sealed, hook_signed FROM apps WHERE id = ?`, appID).Scan(&h.SecretSealed, &req)
	if errors.Is(err, sql.ErrNoRows) {
		return HookSigning{}, ErrNotFound
	}
	h.Required = req == 1
	return h, err
}

// SetHookSecret stores the sealed signing secret of an app.
func (s *Store) SetHookSecret(ctx context.Context, appID int64, sealed []byte) error {
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET hook_secret_sealed = ? WHERE id = ?`, sealed, appID)
	return affected(res, err)
}

// SetHookSigned says whether an app refuses pushes that are not signed.
func (s *Store) SetHookSigned(ctx context.Context, appID int64, required bool) error {
	v := 0
	if required {
		v = 1
	}
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET hook_signed = ? WHERE id = ?`, v, appID)
	return affected(res, err)
}

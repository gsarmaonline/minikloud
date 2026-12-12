package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// States of what a cluster's cloud servers should be.
const (
	CloudPending = "pending"
	CloudInSync  = "in_sync"
	CloudDrifted = "drifted"
	CloudFailed  = "failed"
)

// CloudDesired is what a cluster's cloud servers should be.
type CloudDesired struct {
	ClusterID int64
	AccountID int64
	// Size and Location are for the servers still to be created.
	Size     string
	Location string
	Count    int
	// Generation grows with every change of what is wanted.
	Generation int64
	Status     string
	Message    string
	// Attempts is how many times making it so failed in a row.
	Attempts    int
	NextAttempt time.Time
	ObservedAt  time.Time
	UpdatedAt   time.Time
}

const desiredColumns = `cluster_id, account_id, size, location, count, generation, status, message, attempts, next_attempt, observed_at, updated_at`

func scanDesired(r rowScanner) (CloudDesired, error) {
	var d CloudDesired
	var next, observed, updated int64
	err := r.Scan(&d.ClusterID, &d.AccountID, &d.Size, &d.Location, &d.Count, &d.Generation, &d.Status, &d.Message, &d.Attempts, &next, &observed, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return CloudDesired{}, ErrNotFound
	}
	d.NextAttempt, d.ObservedAt, d.UpdatedAt = time.Unix(next, 0), time.Unix(observed, 0), time.Unix(updated, 0)
	return d, err
}

// CloudDesiredOf returns what a cluster's cloud servers should be, or
// ErrNotFound when minikloud was never asked to make any.
func (s *Store) CloudDesiredOf(ctx context.Context, clusterID int64) (CloudDesired, error) {
	return scanDesired(s.db.QueryRowContext(ctx, `SELECT `+desiredColumns+` FROM cloud_desired WHERE cluster_id = ?`, clusterID))
}

func (s *Store) ListCloudDesired(ctx context.Context) ([]CloudDesired, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+desiredColumns+` FROM cloud_desired ORDER BY cluster_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CloudDesired
	for rows.Next() {
		d, err := scanDesired(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetCloudDesired changes what a cluster should have. It is a new generation,
// and it is pending until something makes it so; nextAttempt is when the loop
// may start on it, which is later than now when a job is started right away.
func (s *Store) SetCloudDesired(ctx context.Context, d CloudDesired, nextAttempt time.Time) (CloudDesired, error) {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO cloud_desired (cluster_id, account_id, size, location, count, generation, status, message, attempts, next_attempt, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, 'pending', '', 0, ?, ?)
		ON CONFLICT(cluster_id) DO UPDATE SET account_id = excluded.account_id, size = excluded.size,
			location = excluded.location, count = excluded.count, generation = generation + 1,
			status = 'pending', message = '', attempts = 0, next_attempt = excluded.next_attempt, updated_at = excluded.updated_at`,
		d.ClusterID, d.AccountID, d.Size, d.Location, d.Count, nextAttempt.Unix(), now)
	if err != nil {
		return CloudDesired{}, err
	}
	return s.CloudDesiredOf(ctx, d.ClusterID)
}

// CloudApplied records that generation was made so. If what is wanted changed
// meanwhile, the cluster stays pending.
func (s *Store) CloudApplied(ctx context.Context, clusterID, generation int64) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE cloud_desired SET status = 'in_sync', message = '', attempts = 0, observed_at = ?, updated_at = ?
		WHERE cluster_id = ? AND generation = ?`, time.Now().Unix(), time.Now().Unix(), clusterID, generation)
	return err
}

// CloudAttemptFailed records that making generation so failed. With giveUp the
// cluster is failed, and nothing tries again until someone asks.
func (s *Store) CloudAttemptFailed(ctx context.Context, clusterID, generation int64, message string, next time.Time, giveUp bool) error {
	status := CloudPending
	if giveUp {
		status = CloudFailed
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE cloud_desired SET status = ?, message = ?, attempts = attempts + 1, next_attempt = ?, updated_at = ?
		WHERE cluster_id = ? AND generation = ?`, status, message, next.Unix(), time.Now().Unix(), clusterID, generation)
	return err
}

// CloudObserved records what a look at the provider found. It changes nothing
// for a cluster that is pending or failed: those have their own message.
func (s *Store) CloudObserved(ctx context.Context, clusterID int64, status, message string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE cloud_desired SET status = ?, message = ?, observed_at = ?
		WHERE cluster_id = ? AND status IN ('in_sync', 'drifted')`, status, message, at.Unix(), clusterID)
	return err
}

// CloudObservedFailed notes that the look itself did not work.
func (s *Store) CloudObservedFailed(ctx context.Context, clusterID int64, message string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE cloud_desired SET message = ?, observed_at = ? WHERE cluster_id = ? AND status IN ('in_sync', 'drifted')`,
		message, at.Unix(), clusterID)
	return err
}

// ShrinkCloudDesired lowers how many servers a cluster should have, to at most
// count: a server someone destroyed is not made again.
func (s *Store) ShrinkCloudDesired(ctx context.Context, clusterID int64, count int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cloud_desired SET count = ?, updated_at = ? WHERE cluster_id = ? AND count > ?`,
		count, time.Now().Unix(), clusterID, count)
	return err
}

// ArmCloudDesired makes a failed or waiting cluster pending again, to be
// tried at once.
func (s *Store) ArmCloudDesired(ctx context.Context, clusterID int64) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE cloud_desired SET status = 'pending', attempts = 0, next_attempt = 0, updated_at = ? WHERE cluster_id = ?`,
		time.Now().Unix(), clusterID)
	return affected(res, err)
}

// CloudAttemptStarted notes that a job is making the cluster so, and that
// nothing should start another before next.
func (s *Store) CloudAttemptStarted(ctx context.Context, clusterID int64, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cloud_desired SET next_attempt = ? WHERE cluster_id = ?`, next.Unix(), clusterID)
	return err
}

// ClusterJobRunning reports whether a job of a kind runs for a cluster.
func (s *Store) ClusterJobRunning(ctx context.Context, clusterID int64, kind string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE cluster_id = ? AND kind = ? AND status = ?`, clusterID, kind, JobRunning).Scan(&n)
	return n > 0, err
}

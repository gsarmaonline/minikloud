package store

import (
	"context"
	"errors"
	"time"
)

// JobPlatformApply is the kind of a job that applies a platform bundle.
const JobPlatformApply = "platform-apply"

// ErrPlatformBusy is returned when a platform job is already running.
var ErrPlatformBusy = errors.New("a platform change is already running on this cluster")

// InstalledComponent is a platform component as it was last applied.
type InstalledComponent struct {
	Component  string
	Version    string
	ConfigHash string
	AppliedAt  time.Time
}

// ClusterAddons returns the optional components turned on for a cluster.
func (s *Store) ClusterAddons(ctx context.Context, clusterID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT component FROM cluster_addons WHERE cluster_id = ? ORDER BY component`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// SetClusterAddons replaces the optional components of a cluster. Nothing
// changes on the cluster until the platform is applied.
func (s *Store) SetClusterAddons(ctx context.Context, clusterID int64, components []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := scanCluster(tx.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, clusterID)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cluster_addons WHERE cluster_id = ?`, clusterID); err != nil {
		return err
	}
	for _, c := range components {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO cluster_addons (cluster_id, component) VALUES (?, ?)`, clusterID, c); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClusterComponents returns what is installed on a cluster.
func (s *Store) ClusterComponents(ctx context.Context, clusterID int64) ([]InstalledComponent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT component, version, config_hash, applied_at FROM cluster_components
		  WHERE cluster_id = ? ORDER BY component`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InstalledComponent
	for rows.Next() {
		var c InstalledComponent
		var applied int64
		if err := rows.Scan(&c.Component, &c.Version, &c.ConfigHash, &applied); err != nil {
			return nil, err
		}
		c.AppliedAt = time.Unix(applied, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// RecordComponent records a component that was applied and is healthy.
func (s *Store) RecordComponent(ctx context.Context, clusterID int64, component, version, hash string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO cluster_components (cluster_id, component, version, config_hash, applied_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (cluster_id, component) DO UPDATE
		   SET version = excluded.version, config_hash = excluded.config_hash, applied_at = excluded.applied_at`,
		clusterID, component, version, hash, time.Now().Unix())
	return err
}

// ForgetComponent records that a component was removed from a cluster.
func (s *Store) ForgetComponent(ctx context.Context, clusterID int64, component string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM cluster_components WHERE cluster_id = ? AND component = ?`, clusterID, component)
	return err
}

// SetPlatformBundle records the bundle version a cluster applied completely.
func (s *Store) SetPlatformBundle(ctx context.Context, clusterID int64, version string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE clusters SET platform_bundle = ? WHERE id = ?`, version, clusterID)
	return err
}

// StartPlatformJob creates a platform job for a cluster. The cluster needs an
// installed k3s server, and only one platform job runs per cluster.
func (s *Store) StartPlatformJob(ctx context.Context, clusterID int64) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()

	c, err := scanCluster(tx.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, clusterID))
	if err != nil {
		return Job{}, err
	}
	if c.ServerNodeID == nil {
		return Job{}, &Precondition{Msg: "install k3s on a node of this cluster first"}
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT k3s_status FROM nodes WHERE id = ?`, *c.ServerNodeID).Scan(&status); err != nil {
		return Job{}, err
	}
	if status != K3sInstalled {
		return Job{}, &Precondition{Msg: "the k3s server of this cluster is not installed and healthy"}
	}
	var running int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE cluster_id = ? AND status = ?`, clusterID, JobRunning).Scan(&running); err != nil {
		return Job{}, err
	}
	if running > 0 {
		return Job{}, ErrPlatformBusy
	}

	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (cluster_id, kind, status, started_at) VALUES (?, ?, ?, ?)`,
		clusterID, JobPlatformApply, JobRunning, now)
	if err != nil {
		return Job{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Job{}, err
	}
	if err := tx.Commit(); err != nil {
		return Job{}, err
	}
	return Job{ID: id, ClusterID: &clusterID, Kind: JobPlatformApply, Status: JobRunning, StartedAt: time.Unix(now, 0)}, nil
}

// LatestClusterJob returns the most recent platform job of a cluster, or
// ErrNotFound.
func (s *Store) LatestClusterJob(ctx context.Context, clusterID int64) (Job, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(id), 0) FROM jobs WHERE cluster_id = ? AND kind = ?`, clusterID, JobPlatformApply).Scan(&id)
	if err != nil {
		return Job{}, err
	}
	if id == 0 {
		return Job{}, ErrNotFound
	}
	return s.Job(ctx, id)
}

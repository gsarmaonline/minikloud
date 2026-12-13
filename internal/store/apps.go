package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Kinds of job that run against an app.
const (
	JobAppDeploy  = "app-deploy"
	JobAppBackup  = "app-backup"
	JobAppRestore = "app-restore"
	JobAppVerify  = "app-verify"
)

// App statuses.
const (
	AppDraft     = "draft"
	AppDeploying = "deploying"
	AppDeployed  = "deployed"
	AppFailed    = "failed"
)

// App is a spec on a cluster. Spec is sealed: it holds secret values.
type App struct {
	ID         int64
	Name       string
	ClusterID  int64
	Spec       []byte
	Status     string
	DeployedAt *time.Time
	CreatedAt  time.Time
	// Environment is the name of the environment the app runs in, or "" for
	// an app that is in none. Base is the name shared by all deployments of
	// one app; it is "" for an app in no environment.
	Environment string
	Base        string
	// Protected is whether the environment is.
	Protected bool
}

const appColumns = `id, name, cluster_id, spec, status, deployed_at, created_at,
	COALESCE((SELECT e.name FROM environments e WHERE e.id = apps.environment_id), ''), base,
	COALESCE((SELECT e.protected FROM environments e WHERE e.id = apps.environment_id), 0)`

func scanApp(row interface{ Scan(...any) error }) (App, error) {
	var a App
	var deployed sql.NullInt64
	var created int64
	if err := row.Scan(&a.ID, &a.Name, &a.ClusterID, &a.Spec, &a.Status, &deployed, &created, &a.Environment, &a.Base, &a.Protected); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return App{}, ErrNotFound
		}
		return App{}, err
	}
	if deployed.Valid {
		t := time.Unix(deployed.Int64, 0)
		a.DeployedAt = &t
	}
	a.CreatedAt = time.Unix(created, 0)
	return a, nil
}

// CreateApp stores a new draft app. ErrConflict means the name is taken.
func (s *Store) CreateApp(ctx context.Context, name string, clusterID int64, sealedSpec []byte) (App, error) {
	if _, err := s.Cluster(ctx, clusterID); err != nil {
		return App{}, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO apps (name, cluster_id, spec, status, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, clusterID, sealedSpec, AppDraft, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return App{}, ErrConflict
		}
		return App{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return App{}, err
	}
	return s.App(ctx, id)
}

func (s *Store) App(ctx context.Context, id int64) (App, error) {
	return scanApp(s.db.QueryRowContext(ctx, `SELECT `+appColumns+` FROM apps WHERE id = ?`, id))
}

func (s *Store) ListApps(ctx context.Context) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appColumns+` FROM apps ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetAppSpec replaces the sealed spec of an app. The name does not change.
func (s *Store) SetAppSpec(ctx context.Context, id int64, sealedSpec []byte) error {
	res, err := s.db.ExecContext(ctx, `UPDATE apps SET spec = ? WHERE id = ?`, sealedSpec, id)
	return affected(res, err)
}

// SetAppStatus records the outcome of a deploy. A successful deploy also
// records its time.
func (s *Store) SetAppStatus(ctx context.Context, id int64, status string) error {
	var res sql.Result
	var err error
	if status == AppDeployed {
		res, err = s.db.ExecContext(ctx, `UPDATE apps SET status = ?, deployed_at = ? WHERE id = ?`,
			status, time.Now().Unix(), id)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE apps SET status = ? WHERE id = ?`, status, id)
	}
	return affected(res, err)
}

func (s *Store) DeleteApp(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM apps WHERE id = ?`, id)
	return affected(res, err)
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// StartAppJob creates a deploy job for an app. The cluster needs a healthy
// k3s server, and one job runs per cluster at a time (a platform apply
// included). The app is marked as deploying in the same step.
func (s *Store) StartAppJob(ctx context.Context, appID int64) (Job, error) {
	return s.startAppJob(ctx, appID, JobAppDeploy, true)
}

// StartAppOp creates a job that works on a deployed app without changing its
// status: a backup or a restore. The same cluster rules apply, and the app
// must have been deployed.
func (s *Store) StartAppOp(ctx context.Context, appID int64, kind string) (Job, error) {
	return s.startAppJob(ctx, appID, kind, false)
}

func (s *Store) startAppJob(ctx context.Context, appID int64, kind string, deploying bool) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()

	app, err := scanApp(tx.QueryRowContext(ctx, `SELECT `+appColumns+` FROM apps WHERE id = ?`, appID))
	if err != nil {
		return Job{}, err
	}
	if !deploying && app.DeployedAt == nil {
		return Job{}, &Precondition{Msg: "the app has not been deployed yet"}
	}
	if !deploying && app.Status == AppDeploying {
		return Job{}, &Precondition{Msg: "the app is being deployed; wait for that to finish"}
	}
	c, err := scanCluster(tx.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, app.ClusterID))
	if err != nil {
		return Job{}, err
	}
	// A cluster of minikloud's own needs its k3s server and its platform; one
	// that exists already needs only to be reachable.
	if c.Kind == KindK3s {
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
		if c.PlatformBundle == "" {
			return Job{}, &Precondition{Msg: "apply the platform to this cluster first"}
		}
	} else if !c.Reachable() {
		return Job{}, &Precondition{Msg: "this cluster has no kubeconfig"}
	}
	var running int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE cluster_id = ? AND status = ?`, c.ID, JobRunning).Scan(&running); err != nil {
		return Job{}, err
	}
	if running > 0 {
		return Job{}, ErrPlatformBusy
	}

	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (cluster_id, app_id, kind, status, started_at) VALUES (?, ?, ?, ?, ?)`,
		c.ID, appID, kind, JobRunning, now)
	if err != nil {
		return Job{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Job{}, err
	}
	if deploying {
		if _, err := tx.ExecContext(ctx, `UPDATE apps SET status = ? WHERE id = ?`, AppDeploying, appID); err != nil {
			return Job{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Job{}, err
	}
	return Job{ID: id, ClusterID: &c.ID, AppID: &appID, Kind: kind, Status: JobRunning,
		StartedAt: time.Unix(now, 0)}, nil
}

// FailInterruptedApps marks apps whose deploy was cut off by a restart.
func (s *Store) FailInterruptedApps(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE apps SET status = ? WHERE status = ?`, AppFailed, AppDeploying)
	return err
}

// LatestAppJobID returns the id of the most recent deploy job of an app, or
// 0 when it has none.
func (s *Store) LatestAppJobID(ctx context.Context, appID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM jobs WHERE app_id = ?`, appID).Scan(&id)
	return id, err
}

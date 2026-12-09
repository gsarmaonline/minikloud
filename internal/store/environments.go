package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Environment is a named place apps run in. It is only a name and a default
// cluster: what differs between environments is in the apps' specs.
type Environment struct {
	ID        int64
	Name      string
	ClusterID *int64
	// Protected environments need a confirmation for every change to their
	// apps, and are not deployed by a push.
	Protected bool
	CreatedAt time.Time
}

func scanEnvironment(row interface{ Scan(...any) error }) (Environment, error) {
	var e Environment
	var cluster sql.NullInt64
	var created int64
	if err := row.Scan(&e.ID, &e.Name, &cluster, &e.Protected, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Environment{}, ErrNotFound
		}
		return Environment{}, err
	}
	if cluster.Valid {
		e.ClusterID = &cluster.Int64
	}
	e.CreatedAt = time.Unix(created, 0)
	return e, nil
}

const environmentColumns = `id, name, cluster_id, protected, created_at`

// CreateEnvironment adds an environment. ErrConflict means the name is taken.
func (s *Store) CreateEnvironment(ctx context.Context, name string, clusterID *int64, protected bool) (Environment, error) {
	if clusterID != nil {
		if _, err := s.Cluster(ctx, *clusterID); err != nil {
			return Environment{}, err
		}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO environments (name, cluster_id, protected, created_at) VALUES (?, ?, ?, ?)`,
		name, clusterID, protected, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Environment{}, ErrConflict
		}
		return Environment{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Environment{}, err
	}
	return s.Environment(ctx, id)
}

func (s *Store) Environment(ctx context.Context, id int64) (Environment, error) {
	return scanEnvironment(s.db.QueryRowContext(ctx, `SELECT `+environmentColumns+` FROM environments WHERE id = ?`, id))
}

func (s *Store) EnvironmentByName(ctx context.Context, name string) (Environment, error) {
	return scanEnvironment(s.db.QueryRowContext(ctx, `SELECT `+environmentColumns+` FROM environments WHERE name = ?`, name))
}

func (s *Store) ListEnvironments(ctx context.Context) ([]Environment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+environmentColumns+` FROM environments ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Environment
	for rows.Next() {
		e, err := scanEnvironment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetEnvironmentCluster changes where an environment's apps go by default.
// Apps already deployed stay where they are.
func (s *Store) SetEnvironmentCluster(ctx context.Context, id int64, clusterID *int64) error {
	if clusterID != nil {
		if _, err := s.Cluster(ctx, *clusterID); err != nil {
			return err
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE environments SET cluster_id = ? WHERE id = ?`, clusterID, id)
	return affected(res, err)
}

// SetEnvironmentProtected turns protection on or off.
func (s *Store) SetEnvironmentProtected(ctx context.Context, id int64, protected bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE environments SET protected = ? WHERE id = ?`, protected, id)
	return affected(res, err)
}

// DeleteEnvironment removes an empty environment.
func (s *Store) DeleteEnvironment(ctx context.Context, id int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apps WHERE environment_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return &Precondition{Msg: "the environment still has apps; delete them first"}
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM environments WHERE id = ?`, id)
	return affected(res, err)
}

// CreateDeployment stores a new draft app that belongs to an environment.
// ErrConflict means the app is already in it, or the name is taken.
func (s *Store) CreateDeployment(ctx context.Context, name, base string, envID, clusterID int64, sealedSpec []byte) (App, error) {
	if _, err := s.Cluster(ctx, clusterID); err != nil {
		return App{}, err
	}
	if _, err := s.Environment(ctx, envID); err != nil {
		return App{}, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO apps (name, cluster_id, spec, status, created_at, environment_id, base) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		name, clusterID, sealedSpec, AppDraft, time.Now().Unix(), envID, base)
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

// AppsOfBase returns every deployment of an app, in every environment.
func (s *Store) AppsOfBase(ctx context.Context, base string) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appColumns+` FROM apps WHERE base = ? ORDER BY name`, base)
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

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// States of an app's resource.
const (
	ResourceApplied  = "applied"
	ResourceDrifted  = "drifted"
	ResourceFailed   = "failed"
	ResourceDetached = "detached"
)

// AppResource is something a cloud account made for an app.
type AppResource struct {
	App, Name, Kind, Module, Account string
	// Vars is the JSON of the module's inputs as last applied.
	Vars       string
	State      string
	Status     string
	Message    string
	ObservedAt time.Time
	UpdatedAt  time.Time
}

const resourceColumns = `app_name, name, kind, module, account, vars, state, status, message, observed_at, updated_at`

func scanResource(r rowScanner) (AppResource, error) {
	var a AppResource
	var observed, updated int64
	err := r.Scan(&a.App, &a.Name, &a.Kind, &a.Module, &a.Account, &a.Vars, &a.State, &a.Status, &a.Message, &observed, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return AppResource{}, ErrNotFound
	}
	a.ObservedAt, a.UpdatedAt = time.Unix(observed, 0), time.Unix(updated, 0)
	return a, err
}

// SaveAppResource records a resource, replacing what was known of it.
func (s *Store) SaveAppResource(ctx context.Context, a AppResource) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_resources (`+resourceColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(app_name, name) DO UPDATE SET kind=excluded.kind, module=excluded.module, account=excluded.account,
		vars=excluded.vars, state=excluded.state, status=excluded.status, message=excluded.message,
		observed_at=excluded.observed_at, updated_at=excluded.updated_at`,
		a.App, a.Name, a.Kind, a.Module, a.Account, a.Vars, a.State, a.Status, a.Message, a.ObservedAt.Unix(), time.Now().Unix())
	return err
}

// AppResourceOf returns one resource, or ErrNotFound.
func (s *Store) AppResourceOf(ctx context.Context, app, name string) (AppResource, error) {
	return scanResource(s.db.QueryRowContext(ctx, `SELECT `+resourceColumns+` FROM app_resources WHERE app_name = ? AND name = ?`, app, name))
}

// AppResources lists the resources of an app, or of every app when app is empty.
func (s *Store) AppResources(ctx context.Context, app string) ([]AppResource, error) {
	q, args := `SELECT `+resourceColumns+` FROM app_resources`, []any{}
	if app != "" {
		q += ` WHERE app_name = ?`
		args = append(args, app)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY app_name, name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppResource
	for rows.Next() {
		a, err := scanResource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteAppResource forgets a resource.
func (s *Store) DeleteAppResource(ctx context.Context, app, name string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM app_resources WHERE app_name = ? AND name = ?`, app, name)
	return err
}

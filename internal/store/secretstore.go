package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SecretStoreConfig is the admin's choice of where secrets live. Kind is
// "builtin" until one is saved.
type SecretStoreConfig struct {
	Kind        string
	Address     string
	Mount       string
	TokenSealed []byte
	UpdatedAt   time.Time
}

// SecretStoreConfig returns the saved choice, or the built-in store.
func (s *Store) SecretStoreConfig(ctx context.Context) (SecretStoreConfig, error) {
	var c SecretStoreConfig
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT kind, address, mount, token_sealed, updated_at FROM secret_store WHERE id = 1`).
		Scan(&c.Kind, &c.Address, &c.Mount, &c.TokenSealed, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return SecretStoreConfig{Kind: "builtin"}, nil
	}
	c.UpdatedAt = time.Unix(at, 0)
	return c, err
}

// SetSecretStoreConfig saves the choice.
func (s *Store) SetSecretStoreConfig(ctx context.Context, c SecretStoreConfig) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO secret_store (id, kind, address, mount, token_sealed, updated_at) VALUES (1,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, address=excluded.address, mount=excluded.mount,
		token_sealed=excluded.token_sealed, updated_at=excluded.updated_at`,
		c.Kind, c.Address, c.Mount, c.TokenSealed, time.Now().Unix())
	return err
}

// PutManagedSecret stores the sealed fields of a built-in secret.
func (s *Store) PutManagedSecret(ctx context.Context, path string, sealed []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO managed_secrets (path, sealed, updated_at) VALUES (?,?,?)
		ON CONFLICT(path) DO UPDATE SET sealed=excluded.sealed, updated_at=excluded.updated_at`, path, sealed, time.Now().Unix())
	return err
}

// ManagedSecret returns the sealed fields of a built-in secret, or ErrNotFound.
func (s *Store) ManagedSecret(ctx context.Context, path string) ([]byte, error) {
	var b []byte
	err := s.db.QueryRowContext(ctx, `SELECT sealed FROM managed_secrets WHERE path = ?`, path).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

// ManagedSecretPaths lists the names of the built-in secrets, with when each
// last changed.
func (s *Store) ManagedSecretPaths(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, updated_at FROM managed_secrets ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var p string
		var at int64
		if err := rows.Scan(&p, &at); err != nil {
			return nil, err
		}
		out[p] = time.Unix(at, 0)
	}
	return out, rows.Err()
}

// DeleteManagedSecret removes a built-in secret; ErrNotFound if it is not there.
func (s *Store) DeleteManagedSecret(ctx context.Context, path string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM managed_secrets WHERE path = ?`, path)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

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
	// ClusterID is the cluster whose OpenBao holds the secrets, for the
	// "openbao-cluster" kind.
	ClusterID *int64
	UpdatedAt time.Time
}

// SecretStoreConfig returns the saved choice, or the built-in store.
func (s *Store) SecretStoreConfig(ctx context.Context) (SecretStoreConfig, error) {
	var c SecretStoreConfig
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT kind, address, mount, token_sealed, cluster_id, updated_at FROM secret_store WHERE id = 1`).
		Scan(&c.Kind, &c.Address, &c.Mount, &c.TokenSealed, &c.ClusterID, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return SecretStoreConfig{Kind: "builtin"}, nil
	}
	c.UpdatedAt = time.Unix(at, 0)
	return c, err
}

// SetSecretStoreConfig saves the choice.
func (s *Store) SetSecretStoreConfig(ctx context.Context, c SecretStoreConfig) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO secret_store (id, kind, address, mount, token_sealed, cluster_id, updated_at) VALUES (1,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, address=excluded.address, mount=excluded.mount,
		token_sealed=excluded.token_sealed, cluster_id=excluded.cluster_id, updated_at=excluded.updated_at`,
		c.Kind, c.Address, c.Mount, c.TokenSealed, c.ClusterID, time.Now().Unix())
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

// ClusterOpenBao is what minikloud keeps to use the OpenBao it installed on a
// cluster. Both values are sealed.
type ClusterOpenBao struct {
	ClusterID int64
	UnsealKey []byte
	RootToken []byte
	Ready     bool
	CreatedAt time.Time
}

// ClusterOpenBao returns the keys of a cluster's OpenBao, or ErrNotFound.
func (s *Store) ClusterOpenBao(ctx context.Context, clusterID int64) (ClusterOpenBao, error) {
	var o ClusterOpenBao
	var ready, at int64
	err := s.db.QueryRowContext(ctx, `SELECT cluster_id, unseal_key_sealed, root_token_sealed, ready, created_at FROM cluster_openbao WHERE cluster_id = ?`, clusterID).
		Scan(&o.ClusterID, &o.UnsealKey, &o.RootToken, &ready, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return ClusterOpenBao{}, ErrNotFound
	}
	o.Ready, o.CreatedAt = ready == 1, time.Unix(at, 0)
	return o, err
}

// SaveClusterOpenBao records the keys of a newly initialised OpenBao.
func (s *Store) SaveClusterOpenBao(ctx context.Context, o ClusterOpenBao) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO cluster_openbao (cluster_id, unseal_key_sealed, root_token_sealed, ready, created_at) VALUES (?,?,?,0,?)`,
		o.ClusterID, o.UnsealKey, o.RootToken, time.Now().Unix())
	return err
}

// SetClusterOpenBaoReady records that the secrets engine is enabled.
func (s *Store) SetClusterOpenBaoReady(ctx context.Context, clusterID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cluster_openbao SET ready = 1 WHERE cluster_id = ?`, clusterID)
	return err
}

// DeleteClusterOpenBao forgets the keys, because the OpenBao they belonged to
// is gone.
func (s *Store) DeleteClusterOpenBao(ctx context.Context, clusterID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM cluster_openbao WHERE cluster_id = ?`, clusterID)
	return err
}

package store

import (
	"context"
	"database/sql"
)

// TailscaleKey returns the sealed auth key, or nil when none is saved.
func (s *Store) TailscaleKey(ctx context.Context) ([]byte, error) {
	var key []byte
	err := s.db.QueryRowContext(ctx, `SELECT auth_key FROM tailscale WHERE id = 1`).Scan(&key)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if len(key) == 0 {
		key = nil
	}
	return key, err
}

// SetTailscaleKey saves the sealed auth key; nil removes it.
func (s *Store) SetTailscaleKey(ctx context.Context, sealed []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tailscale SET auth_key = ? WHERE id = 1`, sealed)
	return err
}

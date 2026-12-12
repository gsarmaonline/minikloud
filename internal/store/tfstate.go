package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// StateVersionsKept is how many writes of a state are kept.
const StateVersionsKept = 50

var (
	// ErrLocked means the state is locked by someone else. The TFState that
	// comes with it says by whom.
	ErrLocked = errors.New("the state is locked")
	// ErrStaleState means a write would replace the state with an older one.
	ErrStaleState = errors.New("the state is older than the one stored")
)

// TFState is a Terraform state minikloud keeps, without its content.
type TFState struct {
	Name      string
	TokenHash []byte
	// Version counts the writes; 0 means there is no state yet.
	Version int
	Serial  int64
	Lineage string
	LockID  string
	// LockInfo is the JSON Terraform sent when it took the lock.
	LockInfo  string
	LockedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Locked reports whether somebody holds the lock.
func (t TFState) Locked() bool { return t.LockID != "" }

// TFStateVersion is one write of a state.
type TFStateVersion struct {
	Version   int
	Serial    int64
	CreatedAt time.Time
}

const tfColumns = `name, token_hash, version, serial, lineage, lock_id, lock_info, locked_at, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanTFState(r rowScanner) (TFState, error) {
	var t TFState
	var locked, created, updated int64
	err := r.Scan(&t.Name, &t.TokenHash, &t.Version, &t.Serial, &t.Lineage, &t.LockID, &t.LockInfo, &locked, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return TFState{}, ErrNotFound
	}
	if locked > 0 {
		t.LockedAt = time.Unix(locked, 0)
	}
	t.CreatedAt, t.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return t, err
}

// CreateTFState adds an empty state guarded by a token (its hash).
func (s *Store) CreateTFState(ctx context.Context, name string, tokenHash []byte) (TFState, error) {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tf_states (name, token_hash, created_at, updated_at) VALUES (?, ?, ?, ?)`, name, tokenHash, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return TFState{}, ErrConflict
		}
		return TFState{}, err
	}
	return s.TFState(ctx, name)
}

func (s *Store) TFState(ctx context.Context, name string) (TFState, error) {
	return scanTFState(s.db.QueryRowContext(ctx, `SELECT `+tfColumns+` FROM tf_states WHERE name = ?`, name))
}

func (s *Store) ListTFStates(ctx context.Context) ([]TFState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+tfColumns+` FROM tf_states ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TFState
	for rows.Next() {
		t, err := scanTFState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SetTFStateToken(ctx context.Context, name string, tokenHash []byte) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tf_states SET token_hash = ? WHERE name = ?`, tokenHash, name)
	return affected(res, err)
}

// DeleteTFState deletes a state with all its versions.
func (s *Store) DeleteTFState(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tf_states WHERE name = ?`, name)
	return affected(res, err)
}

// TFStateContent returns the sealed state and its row. A state that was never
// written has no content, and the content is nil.
func (s *Store) TFStateContent(ctx context.Context, name string) (TFState, []byte, error) {
	t, err := s.TFState(ctx, name)
	if err != nil {
		return t, nil, err
	}
	var content []byte
	err = s.db.QueryRowContext(ctx, `SELECT state FROM tf_states WHERE name = ?`, name).Scan(&content)
	return t, content, err
}

// LockTFState takes the lock with id. When someone holds it already, it returns
// ErrLocked and the state with the holder's id and info.
func (s *Store) LockTFState(ctx context.Context, name, id, info string) (TFState, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE tf_states SET lock_id = ?, lock_info = ?, locked_at = ? WHERE name = ? AND lock_id = ''`,
		id, info, time.Now().Unix(), name)
	if err != nil {
		return TFState{}, err
	}
	t, err := s.TFState(ctx, name)
	if err != nil {
		return t, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return t, ErrLocked
	}
	return t, nil
}

// UnlockTFState releases the lock held with id. An empty id releases it
// whoever holds it, which is for an administrator. Releasing a lock nobody
// holds is not an error.
func (s *Store) UnlockTFState(ctx context.Context, name, id string) (TFState, error) {
	q := `UPDATE tf_states SET lock_id = '', lock_info = '', locked_at = 0 WHERE name = ? AND (lock_id = ? OR lock_id = '')`
	args := []any{name, id}
	if id == "" {
		q = `UPDATE tf_states SET lock_id = '', lock_info = '', locked_at = 0 WHERE name = ?`
		args = args[:1]
	}
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return TFState{}, err
	}
	t, err := s.TFState(ctx, name)
	if err != nil {
		return t, err
	}
	if t.Locked() {
		return t, ErrLocked
	}
	return t, nil
}

// WriteTFState stores a new version of a state. lockID is the id of the lock
// the writer holds, or empty for a writer without one; the write is refused
// with ErrLocked when the state is locked by another. A state with a serial
// lower than the stored one is refused with ErrStaleState, so a slow or
// stale writer cannot undo someone else's apply.
func (s *Store) WriteTFState(ctx context.Context, name, lockID string, sealed []byte, serial int64, lineage string) (TFState, error) {
	return s.writeTFState(ctx, name, lockID, sealed, serial, lineage, true)
}

func (s *Store) writeTFState(ctx context.Context, name, lockID string, sealed []byte, serial int64, lineage string, checkSerial bool) (TFState, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TFState{}, err
	}
	defer tx.Rollback()
	t, err := scanTFState(tx.QueryRowContext(ctx, `SELECT `+tfColumns+` FROM tf_states WHERE name = ?`, name))
	if err != nil {
		return t, err
	}
	if t.Locked() && t.LockID != lockID {
		return t, ErrLocked
	}
	if checkSerial && t.Version > 0 && t.Lineage == lineage && serial < t.Serial {
		return t, ErrStaleState
	}
	now := time.Now().Unix()
	next := t.Version + 1
	if _, err := tx.ExecContext(ctx,
		`UPDATE tf_states SET state = ?, version = ?, serial = ?, lineage = ?, updated_at = ? WHERE name = ?`,
		sealed, next, serial, lineage, now, name); err != nil {
		return t, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tf_state_versions (name, version, state, serial, lineage, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		name, next, sealed, serial, lineage, now); err != nil {
		return t, err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM tf_state_versions WHERE name = ? AND version <= ?`, name, next-StateVersionsKept); err != nil {
		return t, err
	}
	if err := tx.Commit(); err != nil {
		return t, err
	}
	t.Version, t.Serial, t.Lineage = next, serial, lineage
	return t, nil
}

// ClearTFState empties a state, which is what Terraform's delete does. The
// versions stay, so it can be brought back.
func (s *Store) ClearTFState(ctx context.Context, name, lockID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := scanTFState(tx.QueryRowContext(ctx, `SELECT `+tfColumns+` FROM tf_states WHERE name = ?`, name))
	if err != nil {
		return err
	}
	if t.Locked() && t.LockID != lockID {
		return ErrLocked
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE tf_states SET state = NULL, serial = 0, lineage = '', updated_at = ? WHERE name = ?`, time.Now().Unix(), name); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) TFStateVersions(ctx context.Context, name string) ([]TFStateVersion, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT version, serial, created_at FROM tf_state_versions WHERE name = ? ORDER BY version DESC`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TFStateVersion
	for rows.Next() {
		var v TFStateVersion
		var created int64
		if err := rows.Scan(&v.Version, &v.Serial, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = time.Unix(created, 0)
		out = append(out, v)
	}
	return out, rows.Err()
}

// RestoreTFState writes an earlier version again, as a new version. Nobody
// may hold the lock.
func (s *Store) RestoreTFState(ctx context.Context, name string, version int) (TFState, error) {
	var sealed []byte
	var serial int64
	var lineage string
	err := s.db.QueryRowContext(ctx,
		`SELECT state, serial, lineage FROM tf_state_versions WHERE name = ? AND version = ?`, name, version).
		Scan(&sealed, &serial, &lineage)
	if errors.Is(err, sql.ErrNoRows) {
		return TFState{}, ErrNotFound
	}
	if err != nil {
		return TFState{}, err
	}
	return s.writeTFState(ctx, name, "", sealed, serial, lineage, false)
}

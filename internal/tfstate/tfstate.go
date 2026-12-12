// Package tfstate keeps Terraform state for minikloud and for the people who
// run Terraform themselves. Terraform reaches it through its "http" backend, so
// minikloud and Terraform share one state, with one lock between them.
package tfstate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

// MaxSize bounds a state a client may send.
const MaxSize = 32 << 20

var nameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$`)

// ErrInvalid is returned for input that cannot be a state or a name.
var ErrInvalid = errors.New("invalid")

// Service reads and writes states.
type Service struct {
	store *store.Store
	box   *secrets.Box
}

func New(st *store.Store, box *secrets.Box) *Service { return &Service{store: st, box: box} }

func hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func newToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "mk_" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// Create adds an empty state and returns the token that guards it. The token
// is not kept, so this is the only time it can be read.
func (s *Service) Create(ctx context.Context, name string) (store.TFState, string, error) {
	if !nameRe.MatchString(name) {
		return store.TFState{}, "", fmt.Errorf("%w: name a state with lowercase letters, digits and dashes", ErrInvalid)
	}
	token, err := newToken()
	if err != nil {
		return store.TFState{}, "", err
	}
	t, err := s.store.CreateTFState(ctx, name, hash(token))
	return t, token, err
}

// RotateToken replaces the token of a state, which stops the old one working.
func (s *Service) RotateToken(ctx context.Context, name string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	return token, s.store.SetTFStateToken(ctx, name, hash(token))
}

// Authorize reports whether token guards the state. A state that does not
// exist is refused the same way, so names cannot be probed.
func (s *Service) Authorize(ctx context.Context, name, token string) bool {
	t, err := s.store.TFState(ctx, name)
	got := hash(token)
	want := t.TokenHash
	if err != nil || len(want) != len(got) {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func (s *Service) List(ctx context.Context) ([]store.TFState, error) {
	return s.store.ListTFStates(ctx)
}
func (s *Service) Get(ctx context.Context, name string) (store.TFState, error) {
	return s.store.TFState(ctx, name)
}
func (s *Service) Delete(ctx context.Context, name string) error {
	return s.store.DeleteTFState(ctx, name)
}
func (s *Service) Versions(ctx context.Context, name string) ([]store.TFStateVersion, error) {
	return s.store.TFStateVersions(ctx, name)
}

// Read returns the state, or nil when nothing was written yet.
func (s *Service) Read(ctx context.Context, name string) ([]byte, error) {
	_, sealed, err := s.store.TFStateContent(ctx, name)
	if err != nil || sealed == nil {
		return nil, err
	}
	return s.box.Open(sealed)
}

// Write stores a state. lockID is the lock the writer holds, or empty.
func (s *Service) Write(ctx context.Context, name, lockID string, state []byte) (store.TFState, error) {
	var head struct {
		Serial  int64  `json:"serial"`
		Lineage string `json:"lineage"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(state, &head); err != nil || head.Version == 0 {
		return store.TFState{}, fmt.Errorf("%w: this is not a Terraform state", ErrInvalid)
	}
	sealed, err := s.box.Seal(state)
	if err != nil {
		return store.TFState{}, err
	}
	return s.store.WriteTFState(ctx, name, lockID, sealed, head.Serial, head.Lineage)
}

// Clear empties a state.
func (s *Service) Clear(ctx context.Context, name, lockID string) error {
	return s.store.ClearTFState(ctx, name, lockID)
}

// Lock takes the lock with the id in info, the JSON Terraform sends. It
// returns store.ErrLocked and the holder when someone has it.
func (s *Service) Lock(ctx context.Context, name string, info []byte) (store.TFState, error) {
	id, err := LockID(info)
	if err != nil {
		return store.TFState{}, err
	}
	return s.store.LockTFState(ctx, name, id, string(info))
}

// Unlock releases the lock with the id in info. With no info it releases the
// lock whoever holds it, which is for an administrator.
func (s *Service) Unlock(ctx context.Context, name string, info []byte) (store.TFState, error) {
	id := ""
	if len(info) > 0 {
		var err error
		if id, err = LockID(info); err != nil {
			return store.TFState{}, err
		}
	}
	return s.store.UnlockTFState(ctx, name, id)
}

// Restore writes an earlier version of a state again.
func (s *Service) Restore(ctx context.Context, name string, version int) (store.TFState, error) {
	return s.store.RestoreTFState(ctx, name, version)
}

// LockID reads the id from the lock information Terraform sends.
func LockID(info []byte) (string, error) {
	var li struct {
		ID string `json:"ID"`
	}
	if err := json.Unmarshal(info, &li); err != nil || li.ID == "" {
		return "", fmt.Errorf("%w: the lock needs an ID", ErrInvalid)
	}
	return li.ID, nil
}

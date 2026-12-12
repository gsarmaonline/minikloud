package secretstore

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

// builtin keeps secrets in minikloud's database, sealed with its key.
type builtin struct {
	st  *store.Store
	box *secrets.Box
}

func (b builtin) Kind() string { return Builtin }

func (b builtin) Get(ctx context.Context, path string) (map[string]string, error) {
	sealed, err := b.st.ManagedSecret(ctx, path)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	plain, err := b.box.Open(sealed)
	if err != nil {
		return nil, err
	}
	var fields map[string]string
	return fields, json.Unmarshal(plain, &fields)
}

func (b builtin) Put(ctx context.Context, path string, fields map[string]string) error {
	plain, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	sealed, err := b.box.Seal(plain)
	if err != nil {
		return err
	}
	return b.st.PutManagedSecret(ctx, path, sealed)
}

func (b builtin) Delete(ctx context.Context, path string) error {
	err := b.st.DeleteManagedSecret(ctx, path)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

func (b builtin) List(ctx context.Context) ([]string, error) {
	m, err := b.st.ManagedSecretPaths(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func (b builtin) Check(ctx context.Context) error {
	_, err := b.st.ManagedSecretPaths(ctx)
	return err
}

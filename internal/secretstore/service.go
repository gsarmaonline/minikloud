package secretstore

import (
	"context"
	"errors"
	"fmt"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

// Service picks the backend the admin chose.
type Service struct {
	st  *store.Store
	box *secrets.Box
}

func New(st *store.Store, box *secrets.Box) *Service { return &Service{st: st, box: box} }

// Config is the admin's choice, without the token.
type Config struct {
	Kind     string `json:"kind"`
	Address  string `json:"address,omitempty"`
	Mount    string `json:"mount,omitempty"`
	HasToken bool   `json:"has_token"`
}

// Config returns the saved choice.
func (s *Service) Config(ctx context.Context) (Config, error) {
	c, err := s.st.SecretStoreConfig(ctx)
	if err != nil {
		return Config{}, err
	}
	return Config{Kind: c.Kind, Address: c.Address, Mount: c.Mount, HasToken: len(c.TokenSealed) > 0}, nil
}

// Backend returns the chosen backend.
func (s *Service) Backend(ctx context.Context) (Backend, error) {
	c, err := s.st.SecretStoreConfig(ctx)
	if err != nil {
		return nil, err
	}
	return s.build(c, "")
}

func (s *Service) build(c store.SecretStoreConfig, token string) (Backend, error) {
	switch c.Kind {
	case Builtin, "":
		return builtin{st: s.st, box: s.box}, nil
	case OpenBao:
		if token == "" {
			if len(c.TokenSealed) == 0 {
				return nil, errors.New("an OpenBao token is needed")
			}
			plain, err := s.box.Open(c.TokenSealed)
			if err != nil {
				return nil, err
			}
			token = string(plain)
		}
		return NewOpenBao(c.Address, c.Mount, token)
	}
	return nil, fmt.Errorf("unknown secret store %q", c.Kind)
}

// Save makes a backend the one in use, after trying it. An empty token keeps
// the one saved for OpenBao.
func (s *Service) Save(ctx context.Context, kind, address, mount, token string) error {
	c := store.SecretStoreConfig{Kind: kind, Address: address, Mount: mount}
	if kind == OpenBao {
		old, err := s.st.SecretStoreConfig(ctx)
		if err != nil {
			return err
		}
		if token == "" && old.Kind == OpenBao && old.Address == address {
			c.TokenSealed = old.TokenSealed
		} else if token != "" {
			sealed, err := s.box.Seal([]byte(token))
			if err != nil {
				return err
			}
			c.TokenSealed = sealed
		}
	}
	b, err := s.build(c, token)
	if err != nil {
		return err
	}
	if err := b.Check(ctx); err != nil {
		return err
	}
	return s.st.SetSecretStoreConfig(ctx, c)
}

// Resolve reads the value a secret://... reference points to, in the backend in use.
func (s *Service) Resolve(ctx context.Context, ref string) (string, error) {
	b, err := s.Backend(ctx)
	if err != nil {
		return "", err
	}
	return Lookup(ctx, b, ref)
}

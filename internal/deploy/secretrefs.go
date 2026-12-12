package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	"minikloud/internal/secretstore"
	"minikloud/internal/spec"
)

// SecretResolver reads the value a secret://... reference points to.
// *secretstore.Service implements it.
type SecretResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// WithSecrets sets where secret://... references are read from.
func (e *Engine) WithSecrets(r SecretResolver) *Engine {
	e.secretRefs = r
	return e
}

// resolveSecrets replaces the references in an app's secrets with the values
// from the secret store. The stored spec keeps the references, so a value that
// changes in the store reaches the app on its next deploy.
func (e *Engine) resolveSecrets(ctx context.Context, s spec.Spec, log io.Writer) (spec.Spec, error) {
	n := 0
	for _, v := range s.Secrets {
		if secretstore.IsRef(v) {
			n++
		}
	}
	for _, svc := range s.Services {
		for _, v := range svc.Secrets {
			if secretstore.IsRef(v) {
				n++
			}
		}
	}
	if n == 0 {
		return s, nil
	}
	if e.secretRefs == nil {
		return s, errors.New("this app refers to secrets, and minikloud has no secret store")
	}
	fmt.Fprintf(log, "==> Reading %d secret%s from the secret store\n", n, map[bool]string{true: "", false: "s"}[n == 1])
	resolve := func(in map[string]string, where string) (map[string]string, error) {
		if len(in) == 0 {
			return in, nil
		}
		out := make(map[string]string, len(in))
		keys := make([]string, 0, len(in))
		for k := range in {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := in[k]
			if secretstore.IsRef(v) {
				var err error
				if v, err = e.secretRefs.Resolve(ctx, v); err != nil {
					return nil, fmt.Errorf("%s%s: %w", where, k, err)
				}
			}
			out[k] = v
		}
		return out, nil
	}
	var err error
	if s.Secrets, err = resolve(s.Secrets, ""); err != nil {
		return s, err
	}
	if len(s.Services) > 0 {
		services := make(map[string]spec.Service, len(s.Services))
		for name, svc := range s.Services {
			if svc.Secrets, err = resolve(svc.Secrets, "service "+name+": "); err != nil {
				return s, err
			}
			services[name] = svc
		}
		s.Services = services
	}
	return s, nil
}

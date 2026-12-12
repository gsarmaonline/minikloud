// Package secretstore is where the secrets that apps refer to live. An app
// says secret://prod/db-password and minikloud reads it when it deploys, so
// the value never has to be in the app's spec. Where the secrets are kept is
// the admin's choice: minikloud's own sealed store, or an OpenBao server.
//
// A secret is a set of fields. secret://name means its "value" field;
// secret://name#field means another field.
package secretstore

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrNotFound means the backend has no such secret, or no such field of it.
var ErrNotFound = errors.New("secret not found")

// Kinds of backend.
const (
	Builtin = "builtin"
	OpenBao = "openbao"
)

// DefaultField is the field secret://name reads.
const DefaultField = "value"

// Backend is one place secrets can be kept. Every backend holds secrets the
// same way, so apps do not change when the admin moves to another.
type Backend interface {
	Kind() string
	// Get returns the fields of one secret.
	Get(ctx context.Context, path string) (map[string]string, error)
	// Put replaces the fields of one secret.
	Put(ctx context.Context, path string, fields map[string]string) error
	Delete(ctx context.Context, path string) error
	// List returns the names of the secrets, in order.
	List(ctx context.Context) ([]string, error)
	// Check says whether the backend can be used now, and why not.
	Check(ctx context.Context) error
}

// Ref is a reference to a secret in an app's spec.
type Ref struct{ Path, Field string }

const refPrefix = "secret://"

var (
	pathPart = `[A-Za-z0-9][A-Za-z0-9._-]*`
	pathRe   = regexp.MustCompile(`^` + pathPart + `(/` + pathPart + `)*$`)
	fieldRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
)

// IsRef reports whether a spec value is a reference rather than a value.
func IsRef(v string) bool { return strings.HasPrefix(v, refPrefix) }

// ValidPath reports whether a name can be used for a secret.
func ValidPath(p string) bool { return len(p) <= 200 && pathRe.MatchString(p) }

// ParseRef reads secret://path or secret://path#field.
func ParseRef(v string) (Ref, error) {
	rest, ok := strings.CutPrefix(v, refPrefix)
	if !ok {
		return Ref{}, fmt.Errorf("%q is not a secret reference", v)
	}
	path, field, _ := strings.Cut(rest, "#")
	if field == "" {
		field = DefaultField
	}
	if !ValidPath(path) {
		return Ref{}, fmt.Errorf("%q is not a valid secret name: use letters, digits, '.', '_', '-', and '/' between parts", path)
	}
	if !fieldRe.MatchString(field) {
		return Ref{}, fmt.Errorf("%q is not a valid field name", field)
	}
	return Ref{Path: path, Field: field}, nil
}

// Lookup reads the value a reference points to.
func Lookup(ctx context.Context, b Backend, v string) (string, error) {
	ref, err := ParseRef(v)
	if err != nil {
		return "", err
	}
	fields, err := b.Get(ctx, ref.Path)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", fmt.Errorf("the secret %s is not in the %s secret store", ref.Path, b.Kind())
		}
		return "", fmt.Errorf("read the secret %s: %w", ref.Path, err)
	}
	val, ok := fields[ref.Field]
	if !ok {
		return "", fmt.Errorf("the secret %s has no field %q", ref.Path, ref.Field)
	}
	return val, nil
}

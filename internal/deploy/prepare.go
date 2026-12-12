// Package deploy turns an app spec into Kubernetes objects and applies them
// to a cluster.
//
// Each app gets a namespace, app-<name>. Processes become Deployments (web and
// worker) and CronJobs, data attachments become StatefulSets with a volume,
// and the release command becomes a Job that must succeed before the
// processes change. Everything is applied through the cluster's k3s server
// with kubectl, the way the platform bundle is.
package deploy

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"minikloud/internal/spec"
)

// ErrInvalid is wrapped by errors caused by the spec, which the user can fix.
var ErrInvalid = errors.New("invalid app")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// maxAttachmentName leaves room for the names minikloud derives from an
// attachment's: its volumes, backup CronJob and the Jobs made from it.
const maxAttachmentName = 40

// maxName keeps "app-" plus the name inside the 63 characters of a namespace.
const maxName = 59

// Namespace is where an app runs.
func Namespace(app string) string { return "app-" + app }

var nonIdent = regexp.MustCompile(`[^a-z0-9]+`)

// Prepare returns the spec with the attachment settings the user left out
// filled in: a user name, a database name, and a generated password where
// the engine needs one. It never changes a value that is set, so preparing a
// prepared spec returns it unchanged.
func Prepare(s spec.Spec) (spec.Spec, error) {
	if err := s.Validate(); err != nil {
		return spec.Spec{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if len(s.Name) > maxName {
		return spec.Spec{}, invalid("name %q is longer than %d characters", s.Name, maxName)
	}
	for name := range s.Attachments {
		// Generated names add up to 21 characters ("-backup-now-", a time).
		if len(name) > maxAttachmentName {
			return spec.Spec{}, invalid("attachment %q is longer than %d characters", name, maxAttachmentName)
		}
	}
	out := s
	out.Attachments = make(map[string]spec.Attachment, len(s.Attachments))
	for name, a := range s.Attachments {
		if a.Engine == spec.EnginePostgres {
			if a.Username == "" {
				a.Username = "app"
			}
			if a.Database == "" {
				a.Database = strings.Trim(nonIdent.ReplaceAllString(s.Name, "_"), "_")
			}
			if a.Password == "" {
				pw, err := randomHex(24)
				if err != nil {
					return spec.Spec{}, err
				}
				a.Password = pw
			}
		}
		if a.Engine == spec.EngineS3 {
			if a.Username == "" {
				a.Username = "app"
			}
			if a.Database == "" {
				// A bucket name is 3 to 63 characters of lowercase letters,
				// digits and hyphens.
				a.Database = s.Name
				if len(a.Database) < 3 {
					a.Database += "-data"
				}
			}
			if a.Password == "" {
				pw, err := randomHex(24)
				if err != nil {
					return spec.Spec{}, err
				}
				a.Password = pw
			}
		}
		out.Attachments[name] = a
	}
	return out, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// MergeSecrets fills the secret values and attachment passwords that next
// leaves empty from prev. The public form of a spec has no secret values,
// so an edited copy of it keeps the stored ones.
func MergeSecrets(prev, next spec.Spec) spec.Spec {
	fill := func(old, cur map[string]string) map[string]string {
		if len(cur) == 0 {
			return cur
		}
		out := make(map[string]string, len(cur))
		for k, v := range cur {
			if v == "" {
				v = old[k]
			}
			out[k] = v
		}
		return out
	}
	next.Secrets = fill(prev.Secrets, next.Secrets)
	if len(next.Envs) > 0 {
		envs := make(map[string]spec.Override, len(next.Envs))
		for name, o := range next.Envs {
			old := prev.Envs[name]
			o.Secrets = fill(old.Secrets, o.Secrets)
			if len(o.Services) > 0 {
				svcs := make(map[string]spec.ServiceOverride, len(o.Services))
				for n, so := range o.Services {
					so.Secrets = fill(old.Services[n].Secrets, so.Secrets)
					svcs[n] = so
				}
				o.Services = svcs
			}
			envs[name] = o
		}
		next.Envs = envs
	}
	if len(next.Services) > 0 {
		svcs := make(map[string]spec.Service, len(next.Services))
		for name, svc := range next.Services {
			svc.Secrets = fill(prev.Services[name].Secrets, svc.Secrets)
			// A saved token is shown as an empty one, so empty keeps it.
			if b, old := svc.Build, prev.Services[name].Build; b != nil && old != nil && b.Token == "" && b.Repo == old.Repo {
				kept := *b
				kept.Token = old.Token
				svc.Build = &kept
			}
			svcs[name] = svc
		}
		next.Services = svcs
	}
	if len(next.Attachments) > 0 {
		atts := make(map[string]spec.Attachment, len(next.Attachments))
		for name, a := range next.Attachments {
			if old, ok := prev.Attachments[name]; ok && a.Password == "" && old.Engine == a.Engine {
				a.Password = old.Password
			}
			atts[name] = a
		}
		next.Attachments = atts
	}
	return next
}

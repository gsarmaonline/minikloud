package deploy

import (
	"context"
	"fmt"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// RawSpec returns the stored spec of an app as it was written, with its
// environment overrides still in it: the form to show and to edit. Spec is
// what the app runs.
func (e *Engine) RawSpec(app store.App) (spec.Spec, error) {
	plain, err := e.box.Open(app.Spec)
	if err != nil {
		return spec.Spec{}, fmt.Errorf("open spec of app %s: %w", app.Name, err)
	}
	return spec.Parse(plain)
}

// DeploymentName is the name of an app deployed to an environment. It is the
// app's name in the cluster, so it is what the namespace is made from.
func DeploymentName(base, env string) string { return base + "-" + env }

// AddToEnvironment makes a new deployment of an app in an environment, on a
// cluster (the environment's own, when clusterID is 0, or else the app's).
//
// It copies the spec, overrides and all, and none of the secrets: values of
// secrets and attachment passwords are left empty, and a database gets a
// password of its own. An environment must never run with another's
// credentials.
func (e *Engine) AddToEnvironment(ctx context.Context, src store.App, envName string, clusterID int64) (store.App, error) {
	env, err := e.store.EnvironmentByName(ctx, envName)
	if err != nil {
		return store.App{}, err
	}
	if clusterID == 0 {
		clusterID = src.ClusterID
		if env.ClusterID != nil {
			clusterID = *env.ClusterID
		}
	}
	base := src.Base
	if base == "" {
		base = src.Name
	}
	raw, err := e.RawSpec(src)
	if err != nil {
		return store.App{}, err
	}
	public, err := spec.MarshalPublic(raw)
	if err != nil {
		return store.App{}, err
	}
	next, err := spec.Parse(public)
	if err != nil {
		return store.App{}, err
	}
	// A build token is the repository's credential, not the environment's.
	for name, svc := range next.Services {
		if b, old := svc.Build, raw.Services[name].Build; b != nil && old != nil {
			kept := *b
			kept.Token = old.Token
			svc.Build = &kept
			next.Services[name] = svc
		}
	}
	next.Name = DeploymentName(base, envName)
	next, err = Prepare(next)
	if err != nil {
		return store.App{}, err
	}
	sealed, err := e.seal(next)
	if err != nil {
		return store.App{}, err
	}
	return e.store.CreateDeployment(ctx, next.Name, base, env.ID, clusterID, sealed)
}

// UpdateAll applies an edited spec to every deployment of the same app, each
// keeping its own name and its own secrets. Deployments that are being
// deployed are skipped; the names of those are returned.
func (e *Engine) UpdateAll(ctx context.Context, app store.App, next spec.Spec) (skipped []string, err error) {
	siblings := []store.App{app}
	if app.Base != "" {
		if siblings, err = e.store.AppsOfBase(ctx, app.Base); err != nil {
			return nil, err
		}
	}
	// Check the whole change first, so it applies to all or to none.
	type change struct {
		app  store.App
		spec spec.Spec
	}
	var changes []change
	for _, sib := range siblings {
		if sib.Status == store.AppDeploying {
			skipped = append(skipped, sib.Name)
			continue
		}
		prev, err := e.RawSpec(sib)
		if err != nil {
			return nil, err
		}
		n := next
		n.Name = sib.Name
		n, err = Prepare(MergeSecrets(prev, n))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sib.Name, err)
		}
		changes = append(changes, change{sib, n})
	}
	for _, c := range changes {
		sealed, err := e.seal(c.spec)
		if err != nil {
			return nil, err
		}
		if err := e.store.SetAppSpec(ctx, c.app.ID, sealed); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

// CreateInEnvironment stores a spec as the first deployment of a new app, in
// an environment. The spec's name is the app's; the deployment is called
// "<name>-<environment>".
func (e *Engine) CreateInEnvironment(ctx context.Context, envName string, clusterID int64, s spec.Spec) (store.App, error) {
	env, err := e.store.EnvironmentByName(ctx, envName)
	if err != nil {
		return store.App{}, err
	}
	if clusterID == 0 && env.ClusterID != nil {
		clusterID = *env.ClusterID
	}
	base := s.Name
	s.Name = DeploymentName(base, envName)
	s, err = Prepare(s)
	if err != nil {
		return store.App{}, err
	}
	sealed, err := e.seal(s)
	if err != nil {
		return store.App{}, err
	}
	return e.store.CreateDeployment(ctx, s.Name, base, env.ID, clusterID, sealed)
}

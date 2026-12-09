package deploy

import (
	"context"
	"fmt"
	"sort"
	"strings"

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

// ImageChange is one service a promotion would change.
type ImageChange struct {
	Service string `json:"service"`
	// Current is what the service runs now: an image, or "build <repo>@<ref>".
	Current string `json:"current"`
	// Next is the image of the source environment that it would run.
	Next string `json:"next"`
}

// promotion works out what promoting the images of source to target changes,
// and the spec that deploys it. The target keeps everything that is its own
// (variables, replicas, domains, secrets, databases); only the image of each
// service changes, to the one the source runs, so what was tested is what
// goes live. A service that is built from Git is promoted as the image that
// was built, not rebuilt.
func (e *Engine) promotion(ctx context.Context, target, source store.App) (spec.Spec, []ImageChange, error) {
	if target.ID == source.ID || target.Base == "" || target.Base != source.Base {
		return spec.Spec{}, nil, &store.Precondition{Msg: "an app can only be promoted from another environment of the same app"}
	}
	from, err := e.lastDeployed(ctx, source)
	if err != nil {
		return spec.Spec{}, nil, err
	}
	if from == nil {
		return spec.Spec{}, nil, &store.Precondition{Msg: fmt.Sprintf("%s has no successful deploy to promote", source.Name)}
	}
	cur, err := e.Spec(target)
	if err != nil {
		return spec.Spec{}, nil, err
	}
	running, err := e.lastDeployed(ctx, target)
	if err != nil {
		return spec.Spec{}, nil, err
	}
	names := make([]string, 0, len(cur.Services))
	for n := range cur.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	services := make(map[string]spec.Service, len(cur.Services))
	for n, svc := range cur.Services {
		services[n] = svc
	}
	var changes []ImageChange
	for _, n := range names {
		svc := services[n]
		next := from.Services[n].Image
		if next == "" {
			continue
		}
		// Images built on a cluster are in that cluster's own registry.
		if strings.HasPrefix(next, registryPull+"/") && source.ClusterID != target.ClusterID {
			return spec.Spec{}, nil, &store.Precondition{Msg: fmt.Sprintf(
				"service %s of %s runs an image built on its own cluster; promote an image from a registry instead, or keep both environments on one cluster", n, source.Name)}
		}
		current := svc.Image
		if svc.Build != nil {
			current = "build " + svc.Build.Repo
			if svc.Build.Ref != "" {
				current += "@" + svc.Build.Ref
			}
		}
		// What it runs is what its last deploy ran, which a promotion may have
		// made different from what its spec says.
		if running != nil {
			if img := running.Services[n].Image; img == next {
				continue
			} else if img != "" {
				current = img
			}
		} else if svc.Build == nil && svc.Image == next {
			continue
		}
		changes = append(changes, ImageChange{Service: n, Current: current, Next: next})
		svc.Image, svc.Build = next, nil
		services[n] = svc
	}
	if len(changes) == 0 {
		return spec.Spec{}, nil, &store.Precondition{Msg: fmt.Sprintf("%s already runs the images of %s", target.Name, source.Name)}
	}
	cur.Services = services
	cur, err = Prepare(cur)
	return cur, changes, err
}

// lastDeployed is the spec of the last deploy of an app that succeeded: what
// it runs, with the images it was given. It is nil for an app that has not
// deployed.
func (e *Engine) lastDeployed(ctx context.Context, app store.App) (*spec.Spec, error) {
	rels, err := e.store.Releases(ctx, app.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range rels {
		if r.Status != store.JobSucceeded {
			continue
		}
		plain, err := e.box.Open(r.Spec)
		if err != nil {
			return nil, err
		}
		s, err := spec.Parse(plain)
		if err != nil {
			return nil, err
		}
		return &s, nil
	}
	return nil, nil
}

// PromotionPlan says what promoting source to target would change.
func (e *Engine) PromotionPlan(ctx context.Context, target, source store.App) ([]ImageChange, error) {
	_, changes, err := e.promotion(ctx, target, source)
	return changes, err
}

// Promote deploys to target the images that source runs.
func (e *Engine) Promote(ctx context.Context, target, source store.App) (store.Job, error) {
	next, _, err := e.promotion(ctx, target, source)
	if err != nil {
		return store.Job{}, err
	}
	return e.deploy(ctx, target.ID, store.TriggerPromote, &next)
}

// ErrProtected is returned for a push to an app in a protected environment.
var ErrProtected = &store.Precondition{Msg: "this app is in a protected environment: it is deployed by hand, not by a push"}

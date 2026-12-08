package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"minikloud/internal/kube"
	"minikloud/internal/secrets"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// deployTimeout bounds a whole deploy: data services, the release command
// and each process wait for at most about 10 minutes.
const deployTimeout = 90 * time.Minute

// Runner runs work on clusters. *nodes.Manager implements it.
type Runner interface {
	RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error
	RunJob(job store.Job, timeout time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error))
}

// Engine stores apps and deploys them to clusters.
type Engine struct {
	store  *store.Store
	runner Runner
	box    *secrets.Box
	logger *slog.Logger
}

func NewEngine(st *store.Store, runner Runner, box *secrets.Box, logger *slog.Logger) *Engine {
	return &Engine{store: st, runner: runner, box: box, logger: logger}
}

// Spec returns the stored spec of an app.
func (e *Engine) Spec(app store.App) (spec.Spec, error) {
	plain, err := e.box.Open(app.Spec)
	if err != nil {
		return spec.Spec{}, fmt.Errorf("open spec of app %s: %w", app.Name, err)
	}
	return spec.Parse(plain)
}

func (e *Engine) seal(s spec.Spec) ([]byte, error) {
	plain, err := spec.Marshal(s)
	if err != nil {
		return nil, err
	}
	return e.box.Seal(plain)
}

// Create stores a spec as a new app on a cluster. The spec only has to be
// valid; it can be incomplete until it is deployed.
func (e *Engine) Create(ctx context.Context, clusterID int64, s spec.Spec) (store.App, error) {
	s, err := Prepare(s)
	if err != nil {
		return store.App{}, err
	}
	sealed, err := e.seal(s)
	if err != nil {
		return store.App{}, err
	}
	return e.store.CreateApp(ctx, s.Name, clusterID, sealed)
}

// Update replaces the spec of an app. The name cannot change: it is the
// namespace the app runs in. Empty secret values keep the stored ones.
func (e *Engine) Update(ctx context.Context, app store.App, next spec.Spec) error {
	if next.Name != app.Name {
		return invalid("the name of an app cannot change")
	}
	prev, err := e.Spec(app)
	if err != nil {
		return err
	}
	next, err = Prepare(MergeSecrets(prev, next))
	if err != nil {
		return err
	}
	sealed, err := e.seal(next)
	if err != nil {
		return err
	}
	return e.store.SetAppSpec(ctx, app.ID, sealed)
}

// Deploy starts a job that makes the cluster match the stored spec.
func (e *Engine) Deploy(ctx context.Context, appID int64) (store.Job, error) {
	app, err := e.store.App(ctx, appID)
	if err != nil {
		return store.Job{}, err
	}
	s, err := e.Spec(app)
	if err != nil {
		return store.Job{}, err
	}
	cluster, err := e.store.Cluster(ctx, app.ClusterID)
	if err != nil {
		return store.Job{}, err
	}
	opts := Options{TLS: cluster.ACMEEmail != ""}
	if opts.Offsite, err = e.offsiteOf(cluster); err != nil {
		return store.Job{}, err
	}
	if opts.TLS {
		// A certificate request that names a missing issuer never completes.
		installed, err := e.store.ClusterComponents(ctx, cluster.ID)
		if err != nil {
			return store.Job{}, err
		}
		if !slices.ContainsFunc(installed, func(c store.InstalledComponent) bool { return c.Component == "letsencrypt" }) {
			return store.Job{}, &store.Precondition{Msg: "this cluster has a certificate email but no issuer yet: apply the platform to it first"}
		}
	}
	built, steps, err := planBuilds(s, buildTag(time.Now()))
	if err != nil {
		return store.Job{}, err
	}
	if len(steps) > 0 {
		installed, err := e.store.ClusterComponents(ctx, cluster.ID)
		if err != nil {
			return store.Job{}, err
		}
		for _, name := range buildComponents {
			if !slices.ContainsFunc(installed, func(c store.InstalledComponent) bool { return c.Component == name }) {
				return store.Job{}, &store.Precondition{Msg: fmt.Sprintf("this app builds from Git, and %s is not installed on the cluster: apply the platform to it first", name)}
			}
		}
	}
	plan, err := RenderWith(built, opts)
	if err != nil {
		return store.Job{}, err
	}
	script, err := plan.Script()
	if err != nil {
		return store.Job{}, err
	}
	job, err := e.store.StartAppJob(ctx, appID)
	if err != nil {
		return store.Job{}, err
	}
	go e.runner.RunJob(job, deployTimeout, func(ctx context.Context, log io.Writer) error {
		for _, step := range steps {
			if err := e.runner.RunOnServer(ctx, app.ClusterID, step.Script, log); err != nil {
				return fmt.Errorf("build %s: %w", step.Service, err)
			}
		}
		fmt.Fprintf(log, "==> Deploying %s to namespace %s\n", app.Name, plan.Namespace)
		return e.runner.RunOnServer(ctx, app.ClusterID, script, log)
	}, func(ctx context.Context, err error) {
		status := store.AppDeployed
		if err != nil {
			status = store.AppFailed
		}
		if serr := e.store.SetAppStatus(ctx, appID, status); serr != nil && !errors.Is(serr, store.ErrNotFound) {
			e.logger.Error("set app status", "app", appID, "err", serr)
		}
	})
	return job, nil
}

// Status returns the live workloads of an app.
func (e *Engine) Status(ctx context.Context, app store.App) ([]kube.Workload, error) {
	var out bytes.Buffer
	if err := e.runner.RunOnServer(ctx, app.ClusterID, kube.GetScript(Namespace(app.Name)), &out); err != nil {
		return nil, err
	}
	return kube.Parse(out.Bytes())
}

// Remove deletes an app from its cluster, including its namespace and every
// volume in it, and then from the store. If the cluster cannot be reached
// the app stays.
func (e *Engine) Remove(ctx context.Context, app store.App) error {
	if app.Status == store.AppDeploying {
		return &store.Precondition{Msg: "the app is being deployed; wait for that to finish"}
	}
	// A draft was never applied, and the cluster may be gone or down.
	if app.DeployedAt != nil || app.Status == store.AppFailed {
		var log bytes.Buffer
		if err := e.runner.RunOnServer(ctx, app.ClusterID, removeScript(app.Name), &log); err != nil {
			return fmt.Errorf("remove %s from the cluster: %w", app.Name, err)
		}
	}
	return e.store.DeleteApp(ctx, app.ID)
}

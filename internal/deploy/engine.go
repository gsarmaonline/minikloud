package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"minikloud/internal/backend"
	"minikloud/internal/kube"
	"minikloud/internal/secrets"
	"minikloud/internal/spec"
	"minikloud/internal/store"
	"minikloud/internal/tsdb"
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
	// metrics keeps what apps and data services use; nil keeps nothing.
	metrics tsdb.Sink

	mu       sync.Mutex
	queued   map[int64]*Push     // apps with a webhook deploy waiting for the running one, and the push to deploy
	problems map[string]*problem // pod problems seen by the alert check
	client   *http.Client
	// resources makes the cloud resources of apps; nil when nothing can.
	secretRefs SecretResolver
	resources  ResourceRunner
}

func NewEngine(st *store.Store, runner Runner, box *secrets.Box, logger *slog.Logger) *Engine {
	return &Engine{store: st, runner: runner, box: box, logger: logger, queued: map[int64]*Push{}, problems: map[string]*problem{}, client: &http.Client{Timeout: 10 * time.Second}}
}

// Spec returns the spec an app runs: the stored one, with the overrides of
// its environment applied.
func (e *Engine) Spec(app store.App) (spec.Spec, error) {
	s, err := e.RawSpec(app)
	if err != nil {
		return spec.Spec{}, err
	}
	if app.Environment != "" {
		s = s.ForEnv(app.Environment)
	}
	return s, nil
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
	prev, err := e.RawSpec(app)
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
	return e.deploy(ctx, appID, store.TriggerManual, nil)
}

// DeployHook deploys because a Git host reported a push. If a deploy is
// already running, one more is queued for when it ends, so pushes that arrive
// in a burst end in a deploy of the last of them. queued reports that.
//
// push says what was pushed. The services that build from the pushed branch
// build the pushed commit; a push that no service follows is turned down with
// an *Ignored error. A nil push deploys everything as the spec says.
func (e *Engine) DeployHook(ctx context.Context, appID int64, push *Push) (job store.Job, queued bool, err error) {
	app, err := e.store.App(ctx, appID)
	if err != nil {
		return store.Job{}, false, err
	}
	if app.Protected {
		return store.Job{}, false, ErrProtected
	}
	override, err := e.pushSpec(app, push)
	if err != nil {
		return store.Job{}, false, err
	}
	job, err = e.deploy(ctx, appID, store.TriggerWebhook, override)
	if errors.Is(err, store.ErrPlatformBusy) || isDeploying(err) {
		e.queueHook(appID, push)
		return store.Job{}, true, nil
	}
	return job, false, err
}

// pushSpec is the spec a push deploys, or nil when the push changes nothing.
func (e *Engine) pushSpec(app store.App, push *Push) (*spec.Spec, error) {
	if push == nil {
		return nil, nil
	}
	s, err := e.Spec(app)
	if err != nil {
		return nil, err
	}
	s, err = forPush(s, push)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func isDeploying(err error) bool {
	var pre *store.Precondition
	return errors.As(err, &pre) && strings.Contains(pre.Msg, "being deployed")
}

func (e *Engine) queueHook(appID int64, push *Push) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, waiting := e.queued[appID]
	// The newest push wins: the deploy that waits builds the last commit.
	e.queued[appID] = push
	if waiting {
		return
	}
	go func() {
		defer func() {
			e.mu.Lock()
			delete(e.queued, appID)
			e.mu.Unlock()
		}()
		// Wait for the running job; give up after a while.
		for i := 0; i < 600; i++ {
			time.Sleep(time.Second)
			e.mu.Lock()
			push := e.queued[appID]
			e.mu.Unlock()
			var override *spec.Spec
			if app, err := e.store.App(context.Background(), appID); err == nil {
				override, err = e.pushSpec(app, push)
				if err != nil {
					return // what was pushed no longer concerns the app
				}
			}
			_, err := e.deploy(context.Background(), appID, store.TriggerWebhook, override)
			if err == nil || !(errors.Is(err, store.ErrPlatformBusy) || isDeploying(err)) {
				if err != nil {
					e.logger.Warn("queued deploy", "app", appID, "err", err)
				}
				return
			}
		}
	}()
}

// Rollback deploys the services, variables and release command of an earlier
// release again, with the images it ran, and builds nothing. The data
// services and the stored spec stay as they are, so the next ordinary deploy
// builds from the stored spec again.
func (e *Engine) Rollback(ctx context.Context, appID, releaseID int64) (store.Job, error) {
	app, err := e.store.App(ctx, appID)
	if err != nil {
		return store.Job{}, err
	}
	rel, err := e.store.Release(ctx, appID, releaseID)
	if err != nil {
		return store.Job{}, err
	}
	if rel.Status != store.JobSucceeded {
		return store.Job{}, &store.Precondition{Msg: "only a release that deployed successfully can be rolled back to"}
	}
	plain, err := e.box.Open(rel.Spec)
	if err != nil {
		return store.Job{}, fmt.Errorf("open release %d: %w", rel.Version, err)
	}
	old, err := spec.Parse(plain)
	if err != nil {
		return store.Job{}, err
	}
	cur, err := e.Spec(app)
	if err != nil {
		return store.Job{}, err
	}
	cur.Services, cur.Config, cur.Secrets, cur.Release = old.Services, old.Config, old.Secrets, old.Release
	cur, err = Prepare(cur)
	if err != nil {
		return store.Job{}, err
	}
	return e.deploy(ctx, appID, store.TriggerRollback, &cur)
}

// deploy runs one deploy. override replaces the stored spec, for a rollback.
func (e *Engine) deploy(ctx context.Context, appID int64, trigger string, override *spec.Spec) (store.Job, error) {
	app, err := e.store.App(ctx, appID)
	if err != nil {
		return store.Job{}, err
	}
	s, err := e.Spec(app)
	if err != nil {
		return store.Job{}, err
	}
	if override != nil {
		s = *override
	}
	cluster, err := e.store.Cluster(ctx, app.ClusterID)
	if err != nil {
		return store.Job{}, err
	}
	caps := backend.CapabilitiesOf(cluster.Kind)
	opts := OptionsFor(cluster)
	if opts.Offsite, err = e.offsiteOf(cluster); err != nil {
		return store.Job{}, err
	}
	if opts.TLS && caps.Platform {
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
	if len(steps) > 0 && !caps.Builds {
		return store.Job{}, &store.Precondition{Msg: "this app builds from Git, and minikloud has no registry or BuildKit on a cluster it does not install: use an image from a registry instead"}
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
	// Render once to refuse a spec that cannot be deployed before a job
	// starts. The images are only known after the builds, so it renders again.
	if _, err := RenderWith(built, opts); err != nil {
		return store.Job{}, err
	}
	job, err := e.store.StartAppJob(ctx, appID)
	if err != nil {
		return store.Job{}, err
	}
	allow := resourceChangesAllowed(ctx)
	go e.runner.RunJob(job, deployTimeout, func(ctx context.Context, log io.Writer) error {
		// Resources come first: the app's variables are their outputs.
		var err error
		if built, err = e.applyResources(ctx, app, built, allow, log); err != nil {
			return err
		}
		if built, err = e.resolveSecrets(ctx, built, log); err != nil {
			return err
		}
		if len(steps) > 0 {
			pins := &imageScanner{out: log, images: map[string]string{}}
			for _, step := range steps {
				if err := e.runner.RunOnServer(ctx, app.ClusterID, step.Script, pins); err != nil {
					return fmt.Errorf("build %s: %w", step.Service, err)
				}
				if err := pins.flush(); err != nil {
					return err
				}
			}
			built = pinImages(built, steps, pins.images)
		}
		plan, err := RenderWith(built, opts)
		if err != nil {
			return err
		}
		script, err := plan.Script()
		if err != nil {
			return err
		}
		if err := e.recordRelease(ctx, appID, job.ID, built, trigger); err != nil {
			e.logger.Error("record release", "app", appID, "err", err)
		}
		fmt.Fprintf(log, "==> Deploying %s to namespace %s\n", app.Name, plan.Namespace)
		if err := e.runner.RunOnServer(ctx, app.ClusterID, script, log); err != nil {
			return err
		}
		if len(steps) > 0 {
			e.cleanImages(ctx, app, log)
		}
		return nil
	}, func(ctx context.Context, err error) {
		status := store.AppDeployed
		if err != nil {
			status = store.AppFailed
			e.notify(app.ClusterID, fmt.Sprintf("❌ Deploy of %s failed: %v", app.Name, err))
		}
		if serr := e.store.SetAppStatus(ctx, appID, status); serr != nil && !errors.Is(serr, store.ErrNotFound) {
			e.logger.Error("set app status", "app", appID, "err", serr)
		}
	})
	return job, nil
}

// recordRelease stores the spec a deploy runs. A deploy that changes nothing
// takes over the latest release instead of adding another, so a push that
// changes nothing does not push real releases out of the list.
func (e *Engine) recordRelease(ctx context.Context, appID, jobID int64, s spec.Spec, trigger string) error {
	plain, err := spec.Marshal(s)
	if err != nil {
		return err
	}
	if rels, err := e.store.Releases(ctx, appID); err == nil && len(rels) > 0 {
		if prev, err := e.box.Open(rels[0].Spec); err == nil && bytes.Equal(prev, plain) {
			return e.store.SetReleaseJob(ctx, rels[0].ID, jobID)
		}
	}
	sealed, err := e.box.Seal(plain)
	if err != nil {
		return err
	}
	_, err = e.store.AddRelease(ctx, appID, jobID, sealed, trigger)
	return err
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
	return e.RemoveWith(ctx, app, false)
}

// RemoveWith is Remove, and says what becomes of the app's cloud resources:
// they are destroyed with their data when destroyResources is set, and
// otherwise kept, as detached resources that can be destroyed later.
func (e *Engine) RemoveWith(ctx context.Context, app store.App, destroyResources bool) error {
	if app.Status == store.AppDeploying {
		return &store.Precondition{Msg: "the app is being deployed; wait for that to finish"}
	}
	if destroyResources {
		if err := e.CanDestroyResources(ctx, app.Name); err != nil {
			return err
		}
	}
	// A draft was never applied, and the cluster may be gone or down.
	if app.DeployedAt != nil || app.Status == store.AppFailed {
		var log bytes.Buffer
		if err := e.runner.RunOnServer(ctx, app.ClusterID, removeScript(app.Name), &log); err != nil {
			return fmt.Errorf("remove %s from the cluster: %w", app.Name, err)
		}
	}
	// Its images are only taking up space now. Failing to remove them must not
	// keep the app, so this is best effort.
	if app.DeployedAt != nil {
		var log bytes.Buffer
		if err := e.runner.RunOnServer(ctx, app.ClusterID, cleanupScript(app.Name, nil), &log); err != nil {
			e.logger.Warn("clean registry of removed app", "app", app.Name, "err", err)
		}
	}
	recs, err := e.store.AppResources(ctx, app.Name)
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if destroyResources {
			if e.resources == nil {
				return errors.New("minikloud has nothing to destroy resources with")
			}
			var log bytes.Buffer
			if err := e.resources.Destroy(ctx, rec, e.clusterHosts(ctx, app.ClusterID), &log); err != nil {
				return fmt.Errorf("destroy resource %s: %w", rec.Name, err)
			}
			if err := e.store.DeleteAppResource(ctx, app.Name, rec.Name); err != nil {
				return err
			}
		} else if rec.Status != store.ResourceDetached {
			rec.Status, rec.Message = store.ResourceDetached, "its app was deleted; kept, with its data"
			if err := e.store.SaveAppResource(ctx, rec); err != nil {
				return err
			}
		}
	}
	id := strconv.FormatInt(app.ID, 10)
	if e.metrics != nil {
		e.metrics.Forget(ctx, "app", id)
	}
	return e.store.DeleteApp(ctx, app.ID)
}

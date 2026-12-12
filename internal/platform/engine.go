package platform

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"minikloud/internal/backend"
	"minikloud/internal/store"
)

// applyTimeout bounds a whole apply. Each component waits at most about 25
// minutes (Helm job plus rollout), and most finish in a minute or two.
const applyTimeout = 3 * time.Hour

// Runner runs work on clusters. *nodes.Manager implements it.
type Runner interface {
	RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error
	RunJob(job store.Job, timeout time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error))
}

// Engine applies the platform bundle to clusters.
type Engine struct {
	store  *store.Store
	runner Runner
	bundle Bundle
	logger *slog.Logger
}

func NewEngine(st *store.Store, runner Runner, logger *slog.Logger) *Engine {
	return &Engine{store: st, runner: runner, bundle: Current, logger: logger}
}

// managed refuses a cluster whose platform minikloud does not manage.
func managed(c store.Cluster) error {
	if !backend.CapabilitiesOf(c.Kind).Platform {
		return &store.Precondition{Msg: "minikloud does not manage the platform of a cluster it did not install: bring your own ingress controller and cert-manager"}
	}
	return nil
}

// Bundle returns the bundle the engine applies.
func (e *Engine) Bundle() Bundle { return e.bundle }

// Plan returns what applying the bundle to a cluster would do.
func (e *Engine) Plan(ctx context.Context, clusterID int64) (Plan, error) {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return Plan{}, err
	}
	if err := managed(c); err != nil {
		return Plan{}, err
	}
	addons, err := e.store.ClusterAddons(ctx, clusterID)
	if err != nil {
		return Plan{}, err
	}
	installed, err := e.store.ClusterComponents(ctx, clusterID)
	if err != nil {
		return Plan{}, err
	}
	return e.bundle.MakePlanFor(c.PlatformBundle, addons, TLS{Email: c.ACMEEmail, Staging: c.ACMEStaging, Cluster: c.ID}, installed)
}

// SetAddons chooses the optional components of a cluster. It changes the
// desired state only; Apply makes the cluster match it.
func (e *Engine) SetAddons(ctx context.Context, clusterID int64, names []string) error {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return err
	}
	if err := managed(c); err != nil {
		return err
	}
	var clean []string
	for _, name := range names {
		c, ok := e.bundle.Lookup(name)
		if !ok {
			return &store.Precondition{Msg: fmt.Sprintf("unknown component %q", name)}
		}
		if !c.Optional {
			return &store.Precondition{Msg: fmt.Sprintf("%s is always installed", c.Title)}
		}
		if !slices.Contains(clean, name) {
			clean = append(clean, name)
		}
	}
	return e.store.SetClusterAddons(ctx, clusterID, clean)
}

// Apply starts a job that makes a cluster match the bundle.
func (e *Engine) Apply(ctx context.Context, clusterID int64) (store.Job, error) {
	plan, err := e.Plan(ctx, clusterID)
	if err != nil {
		return store.Job{}, err
	}
	job, err := e.store.StartPlatformJob(ctx, clusterID)
	if err != nil {
		return store.Job{}, err
	}
	go e.runner.RunJob(job, applyTimeout, func(ctx context.Context, log io.Writer) error {
		return e.apply(ctx, log, clusterID, plan)
	}, func(context.Context, error) {})
	return job, nil
}

func (e *Engine) apply(ctx context.Context, log io.Writer, clusterID int64, plan Plan) error {
	fmt.Fprintf(log, "==> Applying platform bundle %s", plan.Bundle)
	if plan.Applied != "" && plan.Applied != plan.Bundle {
		fmt.Fprintf(log, " (the cluster has %s)", plan.Applied)
	}
	fmt.Fprintf(log, "\n")
	// A full disk evicts the platform's own pods, so say so before pulling
	// gigabytes of images. This only warns: a failed read changes nothing.
	_ = e.runner.RunOnServer(ctx, clusterID, diskCheckScript, log)
	for _, name := range plan.Unknown {
		fmt.Fprintf(log, "Note: %s is recorded on this cluster and is not in this bundle; it is left as it is.\n", name)
	}
	for _, s := range plan.order() {
		fmt.Fprintf(log, "\n==> %s %s\n", s.verb(), s.Title)
		if s.Action == ActionRemove {
			if err := e.runner.RunOnServer(ctx, clusterID, removeScript(s.Rendered), log); err != nil {
				return fmt.Errorf("remove %s: %w", s.Title, err)
			}
			if err := e.store.ForgetComponent(ctx, clusterID, s.Name); err != nil {
				return err
			}
			continue
		}
		if err := e.runner.RunOnServer(ctx, clusterID, applyScript(s.Rendered), log); err != nil {
			return fmt.Errorf("%s: %w", s.Title, err)
		}
		if err := e.store.RecordComponent(ctx, clusterID, s.Name, s.Version, s.Hash); err != nil {
			return err
		}
	}
	// Evicted pods from an earlier disk-pressure episode only add noise. This
	// is housekeeping: a failure to clean up does not fail the apply.
	var namespaces []string
	for _, s := range plan.Steps {
		if s.Enabled && !slices.Contains(namespaces, s.Namespace) {
			namespaces = append(namespaces, s.Namespace)
		}
	}
	_ = e.runner.RunOnServer(ctx, clusterID, cleanEvictedScript(namespaces), log)
	return e.store.SetPlatformBundle(ctx, clusterID, plan.Bundle)
}

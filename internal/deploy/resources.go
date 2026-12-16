package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"minikloud/internal/resource"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// ResourceRunner makes the cloud resources of apps. *cloud.Provisioner
// implements it.
type ResourceRunner interface {
	Apply(ctx context.Context, app, name string, r spec.Resource, hosts []string, allow bool, log io.Writer) (resource.Applied, error)
	Check(ctx context.Context, app, name string, r spec.Resource, hosts []string) ([]string, error)
	Destroy(ctx context.Context, rec store.AppResource, hosts []string, log io.Writer) error
	Export(ctx context.Context, rec store.AppResource, hosts []string, address string) (map[string]string, error)
}

// WithResources sets what makes the resources of apps.
func (e *Engine) WithResources(r ResourceRunner) *Engine {
	e.resources = r
	return e
}

type allowKey struct{}

// writableCheck is what a ResourceRunner offers to say, before anything is
// started, that a cloud account may not be written to.
type writableCheck interface {
	Writable(ctx context.Context, account string) error
}

// CanDestroyResources refuses when any resource of the app is in a read-only
// cloud account. It is asked before anything of the app is removed.
func (e *Engine) CanDestroyResources(ctx context.Context, app string) error {
	w, ok := e.resources.(writableCheck)
	if !ok {
		return nil
	}
	recs, err := e.store.AppResources(ctx, app)
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if err := w.Writable(ctx, rec.Account); err != nil {
			return err
		}
	}
	return nil
}

// AllowResourceChanges returns a context under which a deploy may destroy or
// replace a resource that holds data.
func AllowResourceChanges(ctx context.Context) context.Context {
	return context.WithValue(ctx, allowKey{}, true)
}

func resourceChangesAllowed(ctx context.Context) bool {
	v, _ := ctx.Value(allowKey{}).(bool)
	return v
}

// clusterHosts are the addresses of the cluster's nodes, which a managed
// database is opened to.
func (e *Engine) clusterHosts(ctx context.Context, clusterID int64) []string {
	nodes, err := e.store.ListNodes(ctx)
	if err != nil {
		return nil
	}
	var hosts []string
	for _, n := range nodes {
		if n.ClusterID != nil && *n.ClusterID == clusterID {
			hosts = append(hosts, n.Host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

func varsJSON(v map[string]string) string {
	if len(v) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(v) // map keys are sorted
	return string(b)
}

// applyResources makes the app's resources what its spec says, and returns
// the spec with their outputs set as the variables Expose names. A resource
// the spec no longer has is detached: it is kept, and shown, until someone
// destroys it.
func (e *Engine) applyResources(ctx context.Context, app store.App, s spec.Spec, allow bool, log io.Writer) (spec.Spec, error) {
	recs, err := e.store.AppResources(ctx, app.Name)
	if err != nil {
		return s, err
	}
	for _, rec := range recs {
		if _, ok := s.Resources[rec.Name]; !ok && rec.Status != store.ResourceDetached {
			rec.Status, rec.Message = store.ResourceDetached, "no longer in the spec; kept, and not destroyed"
			if err := e.store.SaveAppResource(ctx, rec); err != nil {
				return s, err
			}
			fmt.Fprintf(log, "==> Resource %s is not in the spec any more. It is kept, with its data.\n", rec.Name)
		}
	}
	if len(s.Resources) == 0 {
		return s, nil
	}
	if e.resources == nil {
		return s, errors.New("this app has resources, and minikloud has nothing to make them with")
	}
	// The maps are the spec's own: copy before adding to them.
	config, secrets := map[string]string{}, map[string]string{}
	for k, v := range s.Config {
		config[k] = v
	}
	for k, v := range s.Secrets {
		secrets[k] = v
	}
	hosts := e.clusterHosts(ctx, app.ClusterID)
	// All accounts are asked first, so a read-only one does not stop the deploy
	// with half the resources made.
	if w, ok := e.resources.(writableCheck); ok {
		for _, r := range s.Resources {
			if err := w.Writable(ctx, r.Account); err != nil {
				return s, err
			}
		}
	}
	names := make([]string, 0, len(s.Resources))
	for n := range s.Resources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		r := s.Resources[name]
		fmt.Fprintf(log, "==> Resource %s (%s)\n", name, r.Kind)
		rec := store.AppResource{App: app.Name, Name: name, Kind: r.Kind, Account: r.Account, Module: r.Module,
			Vars: varsJSON(r.Vars), State: resourceState(app.Name, name), ObservedAt: time.Now()}
		got, err := e.resources.Apply(ctx, app.Name, name, r, hosts, allow, log)
		if err != nil {
			rec.Status, rec.Message = store.ResourceFailed, trim(err.Error())
			if old, oerr := e.store.AppResourceOf(ctx, app.Name, name); oerr == nil {
				rec.Module, rec.Account = old.Module, old.Account // what is known of it stays
			}
			_ = e.store.SaveAppResource(ctx, rec)
			return s, fmt.Errorf("resource %s: %w", name, err)
		}
		rec.Module, rec.Account, rec.Status = got.Module, got.Account, store.ResourceApplied
		if err := e.store.SaveAppResource(ctx, rec); err != nil {
			return s, err
		}
		keys := make([]string, 0, len(r.Expose))
		for k := range r.Expose {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out, ok := got.Outputs[r.Expose[k]]
			if !ok {
				return s, fmt.Errorf("resource %s: %s gave no output %q", name, got.Module, r.Expose[k])
			}
			if out.Secret {
				secrets[k] = out.Value
			} else {
				config[k] = out.Value
			}
		}
	}
	// What is deployed has the outputs as plain variables, and no resources.
	s.Config, s.Secrets, s.Resources = config, secrets, nil
	return s, nil
}

// resourceState mirrors cloud.ResourceState, so a record names its state.
func resourceState(app, name string) string {
	clean := func(s string) string {
		var b strings.Builder
		dash := false
		for _, r := range strings.ToLower(s) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
				dash = false
			} else if !dash {
				b.WriteByte('-')
				dash = true
			}
		}
		return b.String()
	}
	return "app-" + clean(app) + "-" + clean(name)
}

func trim(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

// Resources lists what is known of an app's resources, or of every app's.
func (e *Engine) Resources(ctx context.Context, app string) ([]store.AppResource, error) {
	return e.store.AppResources(ctx, app)
}

// CheckResources compares each resource of an app with the cloud and records
// whether it drifted. It reports and changes nothing.
func (e *Engine) CheckResources(ctx context.Context, app store.App) error {
	if e.resources == nil {
		return nil
	}
	s, err := e.Spec(app)
	if err != nil {
		return err
	}
	recs, err := e.store.AppResources(ctx, app.Name)
	if err != nil {
		return err
	}
	hosts := e.clusterHosts(ctx, app.ClusterID)
	var errs []error
	for _, rec := range recs {
		r, ok := s.Resources[rec.Name]
		if !ok || rec.Status == store.ResourceDetached || rec.Status == store.ResourceFailed {
			continue
		}
		lines, err := e.resources.Check(ctx, app.Name, rec.Name, r, hosts)
		rec.ObservedAt = time.Now()
		switch {
		case err != nil:
			rec.Message = "could not check: " + trim(err.Error())
			errs = append(errs, fmt.Errorf("%s: %w", rec.Name, err))
		case len(lines) > 0:
			rec.Status, rec.Message = store.ResourceDrifted, trim(strings.Join(lines, "; "))
		default:
			rec.Status, rec.Message = store.ResourceApplied, ""
		}
		if serr := e.store.SaveAppResource(ctx, rec); serr != nil {
			errs = append(errs, serr)
		}
	}
	return errors.Join(errs...)
}

// RunResourceChecks looks at every app's resources now and then until ctx ends.
func (e *Engine) RunResourceChecks(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		apps, err := e.store.ListApps(ctx)
		if err != nil {
			continue
		}
		for _, app := range apps {
			if app.Status == store.AppDeploying {
				continue
			}
			if err := e.CheckResources(ctx, app); err != nil {
				e.logger.Warn("check resources", "app", app.Name, "err", err)
			}
		}
	}
}

// DestroyResource destroys a resource and its data. The caller has asked for
// that by name. A resource an app's spec still has is refused: it would be
// made again by the next deploy.
func (e *Engine) DestroyResource(ctx context.Context, appName, name string, log io.Writer) error {
	rec, err := e.store.AppResourceOf(ctx, appName, name)
	if err != nil {
		return err
	}
	if e.resources == nil {
		return errors.New("minikloud has nothing to destroy resources with")
	}
	if apps, err := e.store.ListApps(ctx); err == nil {
		for _, a := range apps {
			if a.Name != appName {
				continue
			}
			if s, err := e.Spec(a); err == nil {
				if _, ok := s.Resources[name]; ok {
					return &store.Precondition{Msg: fmt.Sprintf("the spec of %s still has %s: remove it from the spec and deploy, then destroy it", appName, name)}
				}
			}
		}
	}
	if err := e.resources.Destroy(ctx, rec, nil, log); err != nil {
		return err
	}
	return e.store.DeleteAppResource(ctx, appName, name)
}

// ExportResource returns the files to run a resource by hand.
func (e *Engine) ExportResource(ctx context.Context, appName, name, address string) (map[string]string, error) {
	rec, err := e.store.AppResourceOf(ctx, appName, name)
	if err != nil {
		return nil, err
	}
	if e.resources == nil {
		return nil, errors.New("minikloud has nothing to make resources with")
	}
	return e.resources.Export(ctx, rec, nil, address)
}

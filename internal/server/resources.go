package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"

	"minikloud/internal/resource"
	"minikloud/internal/spec"
)

var (
	registryOnce sync.Once
	registry     *resource.Registry
	registryErr  error
)

// resources is the registry of embedded modules, read once.
func resources() (*resource.Registry, error) {
	registryOnce.Do(func() { registry, registryErr = resource.Load() })
	return registry, registryErr
}

// checkResources holds an app's resources against the capability map: the
// account must exist, and its provider must have a way to make the kind. It
// runs when the spec is saved, so a kind that provider cannot make is refused
// then and not when Terraform runs.
func (s *Server) checkResources(ctx context.Context, sp spec.Spec) error {
	if len(sp.Resources) == 0 {
		return nil
	}
	reg, err := resources()
	if err != nil {
		return err
	}
	accounts, err := s.store.ListCloudAccounts(ctx)
	if err != nil {
		return err
	}
	provider := map[string]string{}
	for _, a := range accounts {
		provider[a.Name] = a.Provider
	}
	names := make([]string, 0, len(sp.Resources))
	for n := range sp.Resources {
		names = append(names, n)
	}
	sort.Strings(names)
	var problems spec.Problems
	for _, n := range names {
		r := sp.Resources[n]
		prov := ""
		if r.Account != "" {
			var ok bool
			if prov, ok = provider[r.Account]; !ok {
				problems = append(problems, fmt.Sprintf("resource %s: no cloud account %q", n, r.Account))
				continue
			}
		} else if r.Module == "" && !resource.Kind(r.Kind).InClusterKind() {
			problems = append(problems, fmt.Sprintf("resource %s: name a cloud account, or a module", n))
			continue
		}
		plan, err := reg.Resolve(prov, resource.Kind(r.Kind), r.Module)
		if err != nil {
			problems = append(problems, fmt.Sprintf("resource %s: %v", n, err))
			continue
		}
		if plan.Module == nil {
			continue
		}
		for v := range r.Vars {
			if _, ok := plan.Module.Variables[v]; !ok {
				problems = append(problems, fmt.Sprintf("resource %s: %s has no variable %q", n, plan.Module.ID, v))
			}
		}
		for v, d := range plan.Module.Variables {
			if _, ok := r.Vars[v]; d.Required && d.Default == "" && !ok {
				problems = append(problems, fmt.Sprintf("resource %s: %s needs variable %q", n, plan.Module.ID, v))
			}
		}
		for _, out := range r.Expose {
			if _, ok := plan.Module.Outputs[out]; !ok {
				problems = append(problems, fmt.Sprintf("resource %s: %s gives no output %q", n, plan.Module.ID, out))
			}
		}
	}
	if len(problems) > 0 {
		return problems
	}
	return nil
}

// capabilities answers what each provider can make besides servers, and how
// far each offering is tested.
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	reg, err := resources()
	if err != nil {
		s.internalError(w, "capabilities", err)
		return
	}
	providers := []string{"hetzner", "aws"}
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": providers,
		"kinds":     resource.Kinds,
		"map":       reg.Map(providers),
		"modules":   reg.Modules(),
	})
}

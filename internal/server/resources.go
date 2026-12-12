package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"minikloud/internal/resource"
	"minikloud/internal/spec"
	"minikloud/internal/store"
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
func (s *Server) checkResources(ctx context.Context, sp spec.Spec) (spec.Spec, error) {
	if len(sp.Resources) == 0 {
		return sp, nil
	}
	reg, err := resources()
	if err != nil {
		return sp, err
	}
	accounts, err := s.store.ListCloudAccounts(ctx)
	if err != nil {
		return sp, err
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
			// Met in the cluster: the app gets an attachment, which is what
			// the Databases of an app already are, and not a resource.
			if sp.Attachments == nil {
				sp.Attachments = map[string]spec.Attachment{}
			}
			engine := spec.Engine(r.Kind)
			if resource.Kind(r.Kind) == resource.Bucket {
				engine = spec.EngineS3
			}
			sp.Attachments[n] = spec.Attachment{Engine: engine, Version: r.Vars["version"]}
			delete(sp.Resources, n)
			for env, o := range sp.Envs {
				delete(o.Resources, n)
				sp.Envs[env] = o
			}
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
		return sp, problems
	}
	if len(sp.Resources) == 0 {
		sp.Resources = nil
	}
	return sp, nil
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

type resourceView struct {
	App         string     `json:"app"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Module      string     `json:"module"`
	Account     string     `json:"account"`
	Status      string     `json:"status"`
	Message     string     `json:"message,omitempty"`
	State       string     `json:"state"`
	StateLocked bool       `json:"state_locked,omitempty"`
	DataBearing bool       `json:"data_bearing"`
	Tested      string     `json:"tested"`
	ObservedAt  *time.Time `json:"observed_at,omitempty"`
}

func (s *Server) resourceViews(ctx context.Context, recs []store.AppResource) []resourceView {
	reg, _ := resources()
	out := make([]resourceView, 0, len(recs))
	for _, r := range recs {
		v := resourceView{App: r.App, Name: r.Name, Kind: r.Kind, Module: r.Module, Account: r.Account,
			Status: r.Status, Message: r.Message, State: r.State, Tested: "none"}
		if reg != nil {
			if m, ok := reg.Get(r.Module); ok {
				v.DataBearing, v.Tested = m.DataBearing, string(m.Tested)
			}
		}
		if !r.ObservedAt.IsZero() && r.ObservedAt.Unix() > 0 {
			t := r.ObservedAt
			v.ObservedAt = &t
		}
		if s.tfstate != nil {
			if st, err := s.tfstate.Get(ctx, r.State); err == nil {
				v.StateLocked = st.Locked()
			}
		}
		out = append(out, v)
	}
	return out
}

// listResources lists the cloud resources of every app, including the ones
// kept after their app or spec entry went away.
func (s *Server) listResources(w http.ResponseWriter, r *http.Request) {
	recs, err := s.deploy.Resources(r.Context(), "")
	if err != nil {
		s.internalError(w, "list resources", err)
		return
	}
	writeJSON(w, http.StatusOK, s.resourceViews(r.Context(), recs))
}

func (s *Server) appResources(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "app resources", err) {
		return
	}
	recs, err := s.deploy.Resources(r.Context(), app.Name)
	if err != nil {
		s.internalError(w, "app resources", err)
		return
	}
	writeJSON(w, http.StatusOK, s.resourceViews(r.Context(), recs))
}

// checkAppResources compares the app's resources with the cloud now. It
// reports drift and changes nothing.
func (s *Server) checkAppResources(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "check resources", err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if err := s.deploy.CheckResources(ctx, app); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.appResources(w, r)
}

// destroyResource destroys a resource and its data, when asked by its full
// name, "app/resource".
func (s *Server) destroyResource(w http.ResponseWriter, r *http.Request) {
	app, name := r.PathValue("app"), r.PathValue("name")
	if r.URL.Query().Get("confirm") != app+"/"+name {
		writeError(w, http.StatusConflict, "destroying "+name+" deletes its data: confirm by sending confirm="+app+"/"+name)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	var log bytes.Buffer
	if err := s.deploy.DestroyResource(ctx, app, name, &log); err != nil {
		var pre *store.Precondition
		if errors.As(err, &pre) || errors.Is(err, store.ErrNotFound) {
			s.appErr(w, "destroy resource", err)
			return
		}
		s.logger.Warn("destroy resource", "app", app, "resource", name, "err", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) exportResource(w http.ResponseWriter, r *http.Request) {
	app, name := r.PathValue("app"), r.PathValue("name")
	rec, err := s.store.AppResourceOf(r.Context(), app, name)
	if s.appErr(w, "export resource", err) {
		return
	}
	files, err := s.deploy.ExportResource(r.Context(), app, name, s.stateAddress(r, rec.State))
	if err != nil {
		s.internalError(w, "export resource", err)
		return
	}
	s.writeZip(w, rec.State+"-terraform.zip", files)
}

// attachmentView is a database or cache that runs inside an app's cluster.
type attachmentView struct {
	App         string `json:"app"`
	AppID       int64  `json:"app_id"`
	Environment string `json:"environment,omitempty"`
	ClusterID   int64  `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	Name        string `json:"name"`
	Engine      string `json:"engine"`
	Version     string `json:"version,omitempty"`
	Status      string `json:"status"`
}

// listAttachments lists the data services that run in the clusters, which
// the app specs declare under attachments. The cloud ones are resources.
func (s *Server) listAttachments(w http.ResponseWriter, r *http.Request) {
	apps, err := s.store.ListApps(r.Context())
	if err != nil {
		s.internalError(w, "list attachments", err)
		return
	}
	out := []attachmentView{}
	for _, a := range apps {
		raw, err := s.deploy.RawSpec(a)
		if err != nil {
			continue
		}
		sp := raw
		if a.Environment != "" {
			sp = raw.ForEnv(a.Environment)
		}
		if len(sp.Attachments) == 0 {
			continue
		}
		c, err := s.store.Cluster(r.Context(), a.ClusterID)
		if err != nil {
			s.internalError(w, "list attachments", err)
			return
		}
		names := make([]string, 0, len(sp.Attachments))
		for n := range sp.Attachments {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			at := sp.Attachments[n]
			out = append(out, attachmentView{App: a.Name, AppID: a.ID, Environment: a.Environment, ClusterID: a.ClusterID,
				ClusterName: c.Name, Name: n, Engine: string(at.Engine), Version: at.Version, Status: a.Status})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

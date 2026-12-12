package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"minikloud/internal/backend"
	"minikloud/internal/platform"
	"minikloud/internal/store"
)

type componentView struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Optional    bool   `json:"optional"`
	Enabled     bool   `json:"enabled"`
	Namespace   string `json:"namespace"`
	Version     string `json:"version"`
	// Installed is the recorded version; empty when not installed.
	Installed string          `json:"installed"`
	Action    platform.Action `json:"action"`
	// Conditional components are installed only while a cluster setting,
	// such as the certificate email, is set.
	Conditional bool `json:"conditional"`
	// Portal is true when the component has a web UI that minikloud opens,
	// signed in, at /portal/<cluster>/<name>/.
	Portal bool `json:"portal"`
}

type platformView struct {
	Bundle     string          `json:"bundle"`
	Applied    string          `json:"applied"`
	Changes    int             `json:"changes"`
	Components []componentView `json:"components"`
	Unknown    []string        `json:"unknown"`
	// Ready is false until the cluster has a healthy k3s server.
	Ready   bool     `json:"ready"`
	LastJob *jobView `json:"last_job"`
	// ACMEEmail is the Let's Encrypt contact; empty means apps are served
	// over HTTP only.
	ACMEEmail   string `json:"acme_email"`
	ACMEStaging bool   `json:"acme_staging"`
	// Managed is false for a cluster minikloud did not install: it applies no
	// bundle there, and the other settings of the platform do not apply.
	Managed bool `json:"managed"`
	// Issuer is the ClusterIssuer of an unmanaged cluster; empty means HTTP.
	Issuer string `json:"issuer,omitempty"`
}

func (s *Server) platformView(r *http.Request, clusterID int64) (platformView, error) {
	ctx := r.Context()
	c0, err := s.store.Cluster(ctx, clusterID)
	if err != nil {
		return platformView{}, err
	}
	if !backend.CapabilitiesOf(c0.Kind).Platform {
		return platformView{Components: []componentView{}, Unknown: []string{}, Ready: c0.Reachable(), Issuer: c0.Issuer}, nil
	}
	plan, err := s.platform.Plan(ctx, clusterID)
	if err != nil {
		return platformView{}, err
	}
	v := platformView{Bundle: plan.Bundle, Applied: plan.Applied, Changes: plan.Changes(),
		Components: []componentView{}, Unknown: plan.Unknown}
	if v.Unknown == nil {
		v.Unknown = []string{}
	}
	for _, st := range plan.Steps {
		v.Components = append(v.Components, componentView{
			Name: st.Name, Title: st.Title, Description: st.Description, Optional: st.Optional,
			Enabled: st.Enabled, Namespace: st.Namespace, Version: st.Version,
			Installed: st.Installed, Action: st.Action, Conditional: st.When != "", Portal: st.Portal != nil,
		})
	}
	c, err := s.store.Cluster(ctx, clusterID)
	if err != nil {
		return platformView{}, err
	}
	v.ACMEEmail, v.ACMEStaging, v.Managed = c.ACMEEmail, c.ACMEStaging, true
	if server, err := s.nodes.ServerNode(ctx, c); err == nil {
		v.Ready = server.K3sStatus == store.K3sInstalled
	}
	if j, err := s.store.LatestClusterJob(ctx, clusterID); err == nil {
		jv := toJobView(j)
		jv.Log = "" // fetched separately through /api/jobs/{id}
		v.LastJob = &jv
	} else if !errors.Is(err, store.ErrNotFound) {
		return platformView{}, err
	}
	return v, nil
}

func (s *Server) getPlatform(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.platformView(r, id)
	if s.nodeErr(w, "get platform", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) setPlatformAddons(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Addons []string `json:"addons"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	err := s.clusterChange(r.Context(), id, func(ctx context.Context) error { return s.platform.SetAddons(ctx, id, req.Addons) })
	if s.gitWriteErr(w, err) || s.nodeErr(w, "set addons", err) {
		return
	}
	v, err := s.platformView(r, id)
	if s.nodeErr(w, "get platform", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) applyPlatform(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	job, err := s.platform.Apply(r.Context(), id)
	if errors.Is(err, store.ErrPlatformBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if s.nodeErr(w, "apply platform", err) {
		return
	}
	s.logger.Info("platform apply started", "cluster", id, "job", job.ID)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

var emailRe = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}$`)

// setTLS sets the Let's Encrypt contact of a cluster. It changes the desired
// state only: the issuer appears in the platform plan, and apps get
// certificates when the platform is applied and they are deployed again.
func (s *Server) setTLS(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Email   string `json:"email"`
		Staging bool   `json:"staging"`
		// Issuer is the cert-manager ClusterIssuer of a cluster minikloud did
		// not install; the email and staging flag are for the ones it did.
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if c, err := s.store.Cluster(r.Context(), id); err == nil && c.Kind == store.KindKubeconfig {
		req.Issuer = strings.TrimSpace(req.Issuer)
		if req.Issuer != "" && !nodeNameRe.MatchString(req.Issuer) {
			writeError(w, http.StatusBadRequest, "the issuer is the name of a ClusterIssuer: lowercase letters, digits and hyphens, or empty to turn TLS off")
			return
		}
		err := s.clusterChange(r.Context(), id, func(ctx context.Context) error { return s.store.SetClusterIssuer(ctx, id, req.Issuer) })
		if s.gitWriteErr(w, err) || s.nodeErr(w, "set issuer", err) {
			return
		}
		v, err := s.platformView(r, id)
		if s.nodeErr(w, "get platform", err) {
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email != "" && (len(req.Email) > 254 || !emailRe.MatchString(req.Email)) {
		writeError(w, http.StatusBadRequest, "enter an email address, or leave it empty to turn TLS off")
		return
	}
	err := s.clusterChange(r.Context(), id, func(ctx context.Context) error {
		return s.store.SetClusterTLS(ctx, id, req.Email, req.Staging && req.Email != "")
	})
	if s.gitWriteErr(w, err) || s.nodeErr(w, "set tls", err) {
		return
	}
	v, err := s.platformView(r, id)
	if s.nodeErr(w, "get platform", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

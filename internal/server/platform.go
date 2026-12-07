package server

import (
	"encoding/json"
	"errors"
	"net/http"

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
}

func (s *Server) platformView(r *http.Request, clusterID int64) (platformView, error) {
	ctx := r.Context()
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
			Installed: st.Installed, Action: st.Action,
		})
	}
	c, err := s.store.Cluster(ctx, clusterID)
	if err != nil {
		return platformView{}, err
	}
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
	if s.nodeErr(w, "set addons", s.platform.SetAddons(r.Context(), id, req.Addons)) {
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

package server

import (
	"encoding/json"
	"net/http"
	"regexp"
	"time"
)

// envNameRe is a DNS label short enough to sit in the name of a deployment.
var envNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,18}[a-z0-9])?$`)

type environmentView struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	ClusterID *int64    `json:"cluster_id"`
	Apps      int       `json:"apps"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Server) listEnvironments(w http.ResponseWriter, r *http.Request) {
	envs, err := s.store.ListEnvironments(r.Context())
	if err != nil {
		s.internalError(w, "list environments", err)
		return
	}
	apps, err := s.store.ListApps(r.Context())
	if err != nil {
		s.internalError(w, "list environments", err)
		return
	}
	count := map[string]int{}
	for _, a := range apps {
		count[a.Environment]++
	}
	out := make([]environmentView, 0, len(envs))
	for _, e := range envs {
		out = append(out, environmentView{ID: e.ID, Name: e.Name, ClusterID: e.ClusterID, Apps: count[e.Name], CreatedAt: e.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createEnvironment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		ClusterID *int64 `json:"cluster_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !envNameRe.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "the name must be lowercase letters, digits and dashes, up to 20 characters")
		return
	}
	e, err := s.store.CreateEnvironment(r.Context(), req.Name, req.ClusterID)
	if s.appErr(w, "create environment", err) {
		return
	}
	writeJSON(w, http.StatusCreated, environmentView{ID: e.ID, Name: e.Name, ClusterID: e.ClusterID, CreatedAt: e.CreatedAt})
}

// updateEnvironment changes the default cluster of an environment.
func (s *Server) updateEnvironment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		ClusterID *int64 `json:"cluster_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if s.appErr(w, "update environment", s.store.SetEnvironmentCluster(r.Context(), id, req.ClusterID)) {
		return
	}
	e, err := s.store.Environment(r.Context(), id)
	if s.appErr(w, "update environment", err) {
		return
	}
	writeJSON(w, http.StatusOK, environmentView{ID: e.ID, Name: e.Name, ClusterID: e.ClusterID, CreatedAt: e.CreatedAt})
}

func (s *Server) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.appErr(w, "delete environment", s.store.DeleteEnvironment(r.Context(), id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// addToEnvironment deploys an app to another environment: a copy of its spec
// in a new app of its own, without secrets.
func (s *Server) addToEnvironment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Environment string `json:"environment"`
		ClusterID   int64  `json:"cluster_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	src, err := s.store.App(r.Context(), id)
	if s.appErr(w, "add to environment", err) {
		return
	}
	app, err := s.deploy.AddToEnvironment(r.Context(), src, req.Environment, req.ClusterID)
	if s.appErr(w, "add to environment", err) {
		return
	}
	v, err := s.appView(r.Context(), app, true)
	if s.appErr(w, "add to environment", err) {
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

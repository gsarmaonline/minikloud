package server

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"minikloud/internal/store"
)

// envNameRe is a DNS label short enough to sit in the name of a deployment.
var envNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,18}[a-z0-9])?$`)

type environmentView struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	ClusterID *int64    `json:"cluster_id"`
	Protected bool      `json:"protected"`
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
		out = append(out, environmentView{ID: e.ID, Name: e.Name, ClusterID: e.ClusterID, Protected: e.Protected, Apps: count[e.Name], CreatedAt: e.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createEnvironment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		ClusterID *int64 `json:"cluster_id"`
		Protected bool   `json:"protected"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !envNameRe.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "the name must be lowercase letters, digits and dashes, up to 20 characters")
		return
	}
	e, err := s.store.CreateEnvironment(r.Context(), req.Name, req.ClusterID, req.Protected)
	if s.appErr(w, "create environment", err) {
		return
	}
	writeJSON(w, http.StatusCreated, environmentView{ID: e.ID, Name: e.Name, ClusterID: e.ClusterID, Protected: e.Protected, CreatedAt: e.CreatedAt})
}

// updateEnvironment changes an environment. A field that is not in the body
// is left as it is; "cluster_id": null clears the default cluster.
func (s *Server) updateEnvironment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if raw, ok := req["cluster_id"]; ok {
		var cluster *int64
		if err := json.Unmarshal(raw, &cluster); err != nil {
			writeError(w, http.StatusBadRequest, "invalid cluster_id")
			return
		}
		if s.appErr(w, "update environment", s.store.SetEnvironmentCluster(r.Context(), id, cluster)) {
			return
		}
	}
	if raw, ok := req["protected"]; ok {
		var protected bool
		if err := json.Unmarshal(raw, &protected); err != nil {
			writeError(w, http.StatusBadRequest, "invalid protected")
			return
		}
		if s.appErr(w, "update environment", s.store.SetEnvironmentProtected(r.Context(), id, protected)) {
			return
		}
	}
	e, err := s.store.Environment(r.Context(), id)
	if s.appErr(w, "update environment", err) {
		return
	}
	writeJSON(w, http.StatusOK, environmentView{ID: e.ID, Name: e.Name, ClusterID: e.ClusterID, Protected: e.Protected, CreatedAt: e.CreatedAt})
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

// confirmed is true when the app can be changed: it is not in a protected
// environment, or the request carries ?confirm=<the app's name>, which makes
// a script or a click say which app it means.
func (s *Server) confirmed(w http.ResponseWriter, r *http.Request, app store.App) bool {
	if !app.Protected || r.URL.Query().Get("confirm") == app.Name {
		return true
	}
	writeError(w, http.StatusConflict, app.Name+" is in the protected environment "+app.Environment+": confirm by sending confirm="+app.Name)
	return false
}

// promotionSource reads the app to promote from, from ?from=<app id>.
func (s *Server) promotionSource(w http.ResponseWriter, r *http.Request) (store.App, bool) {
	from, err := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	if err != nil || from < 1 {
		writeError(w, http.StatusBadRequest, "from is the id of the app to promote from")
		return store.App{}, false
	}
	src, err := s.store.App(r.Context(), from)
	if s.appErr(w, "promote", err) {
		return store.App{}, false
	}
	return src, true
}

// promotionPlan says which images promoting another environment's app here
// would change.
func (s *Server) promotionPlan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	target, err := s.store.App(r.Context(), id)
	if s.appErr(w, "promote", err) {
		return
	}
	src, ok := s.promotionSource(w, r)
	if !ok {
		return
	}
	changes, err := s.deploy.PromotionPlan(r.Context(), target, src)
	if s.appErr(w, "promote", err) {
		return
	}
	writeJSON(w, http.StatusOK, changes)
}

// promote deploys the images another environment of the app runs.
func (s *Server) promote(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	target, err := s.store.App(r.Context(), id)
	if s.appErr(w, "promote", err) {
		return
	}
	if !s.confirmed(w, r, target) {
		return
	}
	src, ok := s.promotionSource(w, r)
	if !ok {
		return
	}
	job, err := s.deploy.Promote(r.Context(), target, src)
	if s.appErr(w, "promote", err) {
		return
	}
	s.logger.Info("app promotion started", "app", id, "from", src.ID, "job", job.ID)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

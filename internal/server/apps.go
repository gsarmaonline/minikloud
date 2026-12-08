package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/compose"
	"minikloud/internal/deploy"
	"minikloud/internal/kube"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// maxImportBody bounds a compose import: the compose file and the files it
// references.
const maxImportBody = 4 << 20

type importRequest struct {
	Name  string `json:"name"`
	Files []struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	} `json:"files"`
	Env   map[string]string `json:"env"`
	Extra map[string]string `json:"extra"`
}

type importResponse struct {
	// Spec is the converted app as YAML, to review and edit.
	Spec     string            `json:"spec"`
	Findings []compose.Finding `json:"findings"`
	// Deployable is false while a finding blocks the app or needs an answer
	// or the spec is incomplete; Problem says why.
	Deployable bool   `json:"deployable"`
	Problem    string `json:"problem,omitempty"`
}

// importCompose converts a docker-compose project to a spec and a review. It
// stores nothing.
func (s *Server) importCompose(w http.ResponseWriter, r *http.Request) {
	var req importRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImportBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	in := compose.Input{Name: req.Name, Env: req.Env, Extra: map[string][]byte{}}
	for _, f := range req.Files {
		in.Files = append(in.Files, compose.File{Name: f.Name, Content: []byte(f.Content)})
	}
	for name, content := range req.Extra {
		in.Extra[name] = []byte(content)
	}
	res, err := compose.Convert(r.Context(), in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	text, err := spec.Marshal(res.Spec)
	if err != nil {
		s.internalError(w, "marshal spec", err)
		return
	}
	out := importResponse{Spec: string(text), Findings: res.Findings, Deployable: true}
	if out.Findings == nil {
		out.Findings = []compose.Finding{}
	}
	if err := res.Deployable(); err != nil {
		out.Deployable, out.Problem = false, err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

type appView struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	ClusterID   int64      `json:"cluster_id"`
	ClusterName string     `json:"cluster_name"`
	Status      string     `json:"status"`
	DeployedAt  *time.Time `json:"deployed_at"`
	CreatedAt   time.Time  `json:"created_at"`
	// Spec is the spec without secret values or passwords. Sending it back
	// keeps the stored values.
	Spec string `json:"spec,omitempty"`
	// URLs are the addresses the app's domains serve.
	URLs []string `json:"urls"`
	// Problem says why the app cannot be deployed yet.
	Problem   string `json:"problem,omitempty"`
	LastJobID *int64 `json:"last_job_id"`
}

func (s *Server) appView(ctx context.Context, a store.App, detail bool) (appView, error) {
	v := appView{ID: a.ID, Name: a.Name, ClusterID: a.ClusterID, Status: a.Status,
		DeployedAt: a.DeployedAt, CreatedAt: a.CreatedAt}
	c, err := s.store.Cluster(ctx, a.ClusterID)
	if err != nil {
		return appView{}, err
	}
	v.ClusterName = c.Name
	if !detail {
		return v, nil
	}
	sp, err := s.deploy.Spec(a)
	if err != nil {
		return appView{}, err
	}
	text, err := spec.MarshalPublic(sp)
	if err != nil {
		return appView{}, err
	}
	v.Spec = string(text)
	tls := c.ACMEEmail != ""
	v.URLs = []string{}
	for _, name := range sortedNames(sp.Services) {
		for _, d := range sp.Services[name].Domains {
			if tls {
				v.URLs = append(v.URLs, "https://"+d)
			} else {
				v.URLs = append(v.URLs, "http://"+d)
			}
		}
	}
	if _, err := deploy.RenderWith(sp, deploy.Options{TLS: tls}); err != nil {
		v.Problem = err.Error()
	}
	id, err := s.store.LatestAppJobID(ctx, a.ID)
	if err != nil {
		return appView{}, err
	}
	if id != 0 {
		v.LastJobID = &id
	}
	return v, nil
}

func (s *Server) appErr(w http.ResponseWriter, op string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, deploy.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "an app with this name already exists")
	case errors.Is(err, store.ErrPlatformBusy):
		writeError(w, http.StatusConflict, err.Error())
	default:
		return s.nodeErr(w, op, err)
	}
	return true
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	apps, err := s.store.ListApps(r.Context())
	if err != nil {
		s.internalError(w, "list apps", err)
		return
	}
	out := make([]appView, 0, len(apps))
	for _, a := range apps {
		v, err := s.appView(r.Context(), a, false)
		if err != nil {
			s.internalError(w, "list apps", err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClusterID int64  `json:"cluster_id"`
		Spec      string `json:"spec"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImportBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sp, err := spec.Parse([]byte(req.Spec))
	if err != nil {
		writeError(w, http.StatusBadRequest, "spec: "+err.Error())
		return
	}
	app, err := s.deploy.Create(r.Context(), req.ClusterID, sp)
	if s.appErr(w, "create app", err) {
		return
	}
	v, err := s.appView(r.Context(), app, true)
	if err != nil {
		s.internalError(w, "create app", err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "get app", err) {
		return
	}
	v, err := s.appView(r.Context(), app, true)
	if s.appErr(w, "get app", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) updateAppSpec(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Spec string `json:"spec"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImportBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "update app", err) {
		return
	}
	if app.Status == store.AppDeploying {
		writeError(w, http.StatusConflict, "the app is being deployed; wait for that to finish")
		return
	}
	sp, err := spec.Parse([]byte(req.Spec))
	if err != nil {
		writeError(w, http.StatusBadRequest, "spec: "+err.Error())
		return
	}
	if s.appErr(w, "update app", s.deploy.Update(r.Context(), app, sp)) {
		return
	}
	app, err = s.store.App(r.Context(), id)
	if s.appErr(w, "update app", err) {
		return
	}
	v, err := s.appView(r.Context(), app, true)
	if s.appErr(w, "update app", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) deployApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	job, err := s.deploy.Deploy(r.Context(), id)
	if s.appErr(w, "deploy app", err) {
		return
	}
	s.logger.Info("app deploy started", "app", id, "job", job.ID)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

type statusView struct {
	Workloads []kube.Workload `json:"workloads"`
	// Error is set when the cluster could not be asked.
	Error string `json:"error,omitempty"`
}

func (s *Server) appStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "app status", err) {
		return
	}
	out := statusView{Workloads: []kube.Workload{}}
	// A draft has nothing on the cluster to ask about.
	if app.DeployedAt != nil || app.Status != store.AppDraft {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		ws, err := s.deploy.Status(ctx, app)
		if err != nil {
			out.Error = err.Error()
		} else {
			out.Workloads = ws
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "delete app", err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Minute)
	defer cancel()
	if err := s.deploy.Remove(ctx, app); err != nil {
		var pre *store.Precondition
		if errors.As(err, &pre) || errors.Is(err, store.ErrNotFound) {
			s.appErr(w, "delete app", err)
			return
		}
		s.logger.Warn("remove app", "app", id, "err", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) platformHealth(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.Cluster(r.Context(), id); s.nodeErr(w, "platform health", err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	h, err := s.platform.Health(ctx, id)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"components": []any{}, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"components": h})
}

func sortedNames(m map[string]spec.Service) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

type backupsView struct {
	// Settings is the backup policy of every attachment.
	Settings []deploy.BackupSetting `json:"settings"`
	Backups  []deploy.BackupFile    `json:"backups"`
	// Error is set when the cluster could not be asked for the backups.
	Error string `json:"error,omitempty"`
	// Offsite is true when the cluster copies backups to a bucket.
	Offsite bool `json:"offsite"`
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "list backups", err) {
		return
	}
	sp, err := s.deploy.Spec(app)
	if err != nil {
		s.internalError(w, "list backups", err)
		return
	}
	out := backupsView{Settings: deploy.BackupSettings(sp), Backups: []deploy.BackupFile{}}
	if off, err := s.deploy.Offsite(r.Context(), app.ClusterID); err == nil {
		out.Offsite = off.Enabled
	}
	if out.Settings == nil {
		out.Settings = []deploy.BackupSetting{}
	}
	// A draft has no volumes to list.
	if app.DeployedAt != nil {
		files, err := s.deploy.Backups(r.Context(), app)
		if err != nil {
			out.Error = err.Error()
		} else if files != nil {
			out.Backups = files
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) backupNow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Attachment string `json:"attachment"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	job, err := s.deploy.BackupNow(r.Context(), id, req.Attachment)
	if s.appErr(w, "back up app", err) {
		return
	}
	s.logger.Info("app backup started", "app", id, "attachment", req.Attachment, "job", job.ID)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Attachment string `json:"attachment"`
		File       string `json:"file"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	job, err := s.deploy.Restore(r.Context(), id, req.Attachment, req.File)
	if s.appErr(w, "restore app", err) {
		return
	}
	s.logger.Info("app restore started", "app", id, "attachment", req.Attachment, "file", req.File, "job", job.ID)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

func (s *Server) getOffsite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.deploy.Offsite(r.Context(), id)
	if s.appErr(w, "get offsite", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// setOffsite sets the bucket a cluster's backups are copied to. An empty
// secret keeps the stored one, and an empty request turns it off. Apps use it
// from their next deploy.
func (s *Server) setOffsite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req deploy.Offsite
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for _, f := range []*string{&req.Endpoint, &req.Region, &req.Bucket, &req.Prefix, &req.AccessKeyID} {
		*f = strings.TrimSpace(*f)
	}
	req.Prefix = strings.Trim(req.Prefix, "/")
	v, err := s.deploy.SetOffsite(r.Context(), id, req)
	if s.appErr(w, "set offsite", err) {
		return
	}
	s.logger.Info("offsite backups set", "cluster", id, "enabled", v.Enabled)
	writeJSON(w, http.StatusOK, v)
}

type podsView struct {
	Pods []kube.Pod `json:"pods"`
	// Error is set when the cluster could not be read, so the page can still
	// show the rest.
	Error string `json:"error,omitempty"`
}

func (s *Server) appPods(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "app pods", err) {
		return
	}
	out := podsView{Pods: []kube.Pod{}}
	if app.DeployedAt != nil || app.Status != store.AppDraft {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		pods, err := s.deploy.Pods(ctx, app)
		if err != nil {
			out.Error = err.Error()
		} else {
			out.Pods = pods
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type logsView struct {
	Log string `json:"log"`
}

// appLogs returns the last lines of one container of one pod. It is a plain
// read, not a stream; the page asks again to follow a log.
func (s *Server) appLogs(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "app logs", err) {
		return
	}
	q := r.URL.Query()
	tail, _ := strconv.Atoi(q.Get("tail"))
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	log, err := s.deploy.Logs(ctx, app, q.Get("pod"), q.Get("container"), tail, q.Get("previous") == "true")
	if s.appErr(w, "app logs", err) {
		return
	}
	writeJSON(w, http.StatusOK, logsView{Log: log})
}

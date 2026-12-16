package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ClusterID   int64  `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	// Environment is where the app runs, and Base is the name all its
	// deployments share; both are empty for an app in no environment.
	Environment string `json:"environment,omitempty"`
	Base        string `json:"base,omitempty"`
	// Protected: changes to this app need ?confirm=<its name>.
	Protected  bool       `json:"protected,omitempty"`
	Status     string     `json:"status"`
	DeployedAt *time.Time `json:"deployed_at"`
	CreatedAt  time.Time  `json:"created_at"`
	// Spec is the spec without secret values or passwords. Sending it back
	// keeps the stored values.
	Spec string `json:"spec,omitempty"`
	// ManagedBy is the file in the sync repository that declares the app, while
	// Git sync applies it: a change made here is committed to it. GitCommit is
	// the commit the editor is based on.
	ManagedBy string `json:"managed_by,omitempty"`
	GitCommit string `json:"git_commit,omitempty"`
	// URLs are the addresses the app's domains serve.
	URLs []string `json:"urls"`
	// Problem says why the app cannot be deployed yet.
	Problem   string `json:"problem,omitempty"`
	LastJobID *int64 `json:"last_job_id"`
	// Services are the processes as this app runs them, environment
	// overrides applied.
	Services []serviceView `json:"services,omitempty"`
	// Warnings are risks to the app's data, such as backups that stay on the
	// cluster they protect.
	Warnings []string `json:"warnings,omitempty"`
}

// serviceView is what can be scaled of one process.
type serviceView struct {
	Name     string    `json:"name"`
	Replicas int       `json:"replicas"`
	Size     spec.Size `json:"size"`
	// Scheduled processes run one at a time and cannot be given more replicas.
	Scheduled bool `json:"scheduled,omitempty"`
}

func (s *Server) appView(ctx context.Context, a store.App, detail bool) (appView, error) {
	v := appView{ID: a.ID, Name: a.Name, ClusterID: a.ClusterID, Status: a.Status,
		DeployedAt: a.DeployedAt, CreatedAt: a.CreatedAt, Environment: a.Environment, Base: a.Base, Protected: a.Protected}
	c, err := s.store.Cluster(ctx, a.ClusterID)
	if err != nil {
		return appView{}, err
	}
	v.ClusterName = c.Name
	if !detail {
		return v, nil
	}
	raw, err := s.deploy.RawSpec(a)
	if err != nil {
		return appView{}, err
	}
	sp := raw
	if a.Environment != "" {
		sp = raw.ForEnv(a.Environment)
	}
	text, err := spec.MarshalPublic(raw)
	if err != nil {
		return appView{}, err
	}
	v.Spec = string(text)
	if v.ManagedBy, _ = s.gitsync.Managed(ctx, a.Name); v.ManagedBy != "" {
		if g, err := s.store.GitSync(ctx); err == nil {
			v.GitCommit = g.LastCommit
		}
	}
	opts := deploy.OptionsFor(c)
	tls := opts.TLS
	v.URLs = []string{}
	for _, name := range sortedNames(sp.Services) {
		svc := sp.Services[name]
		v.Services = append(v.Services, serviceView{Name: name, Replicas: svc.Replicas, Size: svc.Size, Scheduled: svc.Schedule != ""})
		for _, d := range svc.Domains {
			if tls {
				v.URLs = append(v.URLs, "https://"+d)
			} else {
				v.URLs = append(v.URLs, "http://"+d)
			}
		}
	}
	if _, err := deploy.RenderWith(sp, opts); err != nil {
		v.Problem = err.Error()
	}
	if w, err := s.deploy.BackupWarnings(ctx, a); err == nil {
		v.Warnings = w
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
		// Environment makes the app a deployment in that environment.
		Environment string `json:"environment"`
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
	sp, err = s.checkResources(r.Context(), sp)
	if err != nil {
		writeError(w, http.StatusBadRequest, "spec: "+err.Error())
		return
	}
	var app store.App
	switch {
	case req.Environment != "":
		app, err = s.deploy.CreateInEnvironment(r.Context(), req.Environment, req.ClusterID, sp)
	case s.gitsync.Active(r.Context()):
		// The repository is the source: the app is committed to it first.
		err = s.gitsync.CreateApp(r.Context(), req.ClusterID, sp, func(ctx context.Context) (err error) {
			app, err = s.deploy.Create(ctx, req.ClusterID, sp)
			return err
		})
		if s.gitWriteErr(w, err) {
			return
		}
	default:
		app, err = s.deploy.Create(r.Context(), req.ClusterID, sp)
	}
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
		// All applies the change to every environment the app is in.
		All bool `json:"all"`
		// Base is the commit of the sync repository the editor was shown.
		Base string `json:"base"`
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
	sp, err = s.checkResources(r.Context(), sp)
	if err != nil {
		writeError(w, http.StatusBadRequest, "spec: "+err.Error())
		return
	}
	if s.saveSpec(w, r, app, sp, req.All, req.Base) {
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
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "deploy app", err) {
		return
	}
	if !s.confirmed(w, r, app) {
		return
	}
	// An empty body is an ordinary deploy.
	var req struct {
		AllowResourceChanges bool `json:"allow_resource_changes"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req)
	ctx := r.Context()
	if req.AllowResourceChanges {
		ctx = deploy.AllowResourceChanges(ctx)
	}
	job, err := s.deploy.Deploy(ctx, id)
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
	if !s.confirmed(w, r, app) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Minute)
	defer cancel()
	// Resources hold data, so destroying them is asked for by name.
	destroy := r.URL.Query().Get("destroy_resources")
	if destroy != "" && destroy != app.Name {
		writeError(w, http.StatusBadRequest, "destroy_resources is the name of the app, "+app.Name)
		return
	}
	if destroy != "" {
		// Before anything is removed, including the app's file in Git.
		if err := s.deploy.CanDestroyResources(ctx, app.Name); s.appErr(w, "delete app", err) {
			return
		}
	}
	remove := func(ctx context.Context) error { return s.deploy.RemoveWith(ctx, app, destroy != "") }
	if app.Environment == "" && s.gitsync.Active(ctx) {
		// The repository is the source: the file goes first.
		err = s.gitsync.DeleteApp(ctx, app, remove)
		if s.gitWriteErr(w, err) {
			return
		}
	} else {
		err = remove(ctx)
	}
	if err != nil {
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
	// Warnings are why the backups cannot be relied on: none are being made,
	// they are kept only where the data is, or the last restore test failed.
	Warnings []string `json:"warnings"`
	// Checks are the restore tests: the last result for each attachment.
	Checks []checkView `json:"checks"`
}

type checkView struct {
	Attachment string    `json:"attachment"`
	File       string    `json:"file"`
	Source     string    `json:"source"`
	Status     string    `json:"status"`
	Detail     string    `json:"detail"`
	CheckedAt  time.Time `json:"checked_at"`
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
	out := backupsView{Settings: deploy.BackupSettings(sp), Backups: []deploy.BackupFile{}, Warnings: []string{}, Checks: []checkView{}}
	if w, err := s.deploy.BackupWarnings(r.Context(), app); err == nil {
		out.Warnings = append(out.Warnings, w...)
	}
	if checks, err := s.deploy.BackupChecks(r.Context(), app.ID); err == nil {
		for _, c := range checks {
			out.Checks = append(out.Checks, checkView{Attachment: c.Attachment, File: c.File, Source: c.Source, Status: c.Status, Detail: c.Detail, CheckedAt: c.CheckedAt})
			if c.Status == store.CheckFailed {
				out.Warnings = append(out.Warnings, fmt.Sprintf("%s: the last restore test failed (%s): %s", c.Attachment, c.File, c.Detail))
			}
		}
	}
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
		} else {
			if files != nil {
				out.Backups = files
			}
			out.Warnings = append(out.Warnings, deploy.StaleBackups(out.Settings, files, *app.DeployedAt, time.Now())...)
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

// verifyBackup starts a test restore of a backup into a scratch database. It
// reads the backup and changes nothing of the app's data.
func (s *Server) verifyBackup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Attachment string `json:"attachment"`
		// File is the backup to test; empty is the newest.
		File string `json:"file"`
		// Offsite tests the copy in the bucket instead of the one on the cluster.
		Offsite bool `json:"offsite"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	job, err := s.deploy.VerifyBackup(r.Context(), id, req.Attachment, req.File, req.Offsite)
	if s.appErr(w, "verify backup", err) {
		return
	}
	s.logger.Info("backup test started", "app", id, "attachment", req.Attachment, "offsite", req.Offsite, "job", job.ID)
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
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "restore app", err) {
		return
	}
	if !s.confirmed(w, r, app) {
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

// testOffsite tries the target in the form without saving it.
func (s *Server) testOffsite(w http.ResponseWriter, r *http.Request) {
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
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	res, err := s.deploy.TestOffsite(ctx, id, req)
	if s.appErr(w, "test offsite", err) {
		return
	}
	writeJSON(w, http.StatusOK, res)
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
	log, err := s.deploy.Logs(ctx, app, q.Get("pod"), q.Get("container"), tail, q.Get("previous") == "true", q.Get("since"))
	if s.appErr(w, "app logs", err) {
		return
	}
	writeJSON(w, http.StatusOK, logsView{Log: log})
}

type releaseView struct {
	ID        int64             `json:"id"`
	Version   int               `json:"version"`
	Status    string            `json:"status"`
	Trigger   string            `json:"trigger"`
	CreatedAt time.Time         `json:"created_at"`
	JobID     *int64            `json:"job_id"`
	Images    map[string]string `json:"images"`
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.App(r.Context(), id); s.appErr(w, "list releases", err) {
		return
	}
	rels, err := s.deploy.Releases(r.Context(), id)
	if s.appErr(w, "list releases", err) {
		return
	}
	out := make([]releaseView, 0, len(rels))
	for _, rel := range rels {
		out = append(out, releaseView{ID: rel.ID, Version: rel.Version, Status: rel.Status, Trigger: rel.Trigger,
			CreatedAt: rel.CreatedAt, JobID: rel.JobID, Images: rel.Images})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) rollbackApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rid, err := strconv.ParseInt(r.PathValue("release"), 10, 64)
	if err != nil || rid < 1 {
		writeError(w, http.StatusBadRequest, "invalid release")
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "roll back app", err) {
		return
	}
	if !s.confirmed(w, r, app) {
		return
	}
	job, err := s.deploy.Rollback(r.Context(), id, rid)
	if s.appErr(w, "roll back app", err) {
		return
	}
	s.logger.Info("app rollback started", "app", id, "release", rid, "job", job.ID)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

type hookView struct {
	// Path is the URL path a Git host calls with a POST. The host and scheme
	// are the ones the page is served from.
	Path string `json:"path"`
	// Builds is false when no service builds from Git, so a push has
	// nothing to rebuild.
	Builds bool `json:"builds"`
	// Secret is the signing secret to give the Git host (GitHub's secret
	// field, GitLab's secret token). RequireSigned refuses unsigned pushes.
	Secret        string `json:"secret,omitempty"`
	RequireSigned bool   `json:"require_signed"`
}

func (s *Server) getHook(w http.ResponseWriter, r *http.Request) {
	s.hookResponse(w, r, false)
}

func (s *Server) rotateHook(w http.ResponseWriter, r *http.Request) {
	s.hookResponse(w, r, true)
}

func (s *Server) hookResponse(w http.ResponseWriter, r *http.Request, rotate bool) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "app hook", err) {
		return
	}
	var token string
	if rotate {
		token, err = s.store.RotateHookToken(r.Context(), id)
	} else {
		token, err = s.store.HookToken(r.Context(), id)
	}
	if s.appErr(w, "app hook", err) {
		return
	}
	builds, err := s.deploy.HasBuild(app)
	if s.appErr(w, "app hook", err) {
		return
	}
	s.writeHook(w, r, id, token, builds)
}

func (s *Server) writeHook(w http.ResponseWriter, r *http.Request, id int64, token string, builds bool) {
	secret, err := s.hookSecret(r.Context(), id)
	if s.appErr(w, "app hook", err) {
		return
	}
	signing, err := s.store.HookSigning(r.Context(), id)
	if s.appErr(w, "app hook", err) {
		return
	}
	writeJSON(w, http.StatusOK, hookView{Path: "/api/hooks/" + strconv.FormatInt(id, 10) + "/" + token, Builds: builds,
		Secret: secret, RequireSigned: signing.Required})
}

// setHook changes how an app treats pushes: whether it refuses unsigned ones.
func (s *Server) setHook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RequireSigned bool `json:"require_signed"`
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if s.appErr(w, "set hook", s.store.SetHookSigned(r.Context(), id, req.RequireSigned)) {
		return
	}
	s.hookResponse(w, r, false)
}

// rotateHookSecretHandler makes a new signing secret, which the Git host must be given.
func (s *Server) rotateHookSigning(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := s.store.App(r.Context(), id); s.appErr(w, "rotate signing secret", err) {
		return
	}
	if _, err := s.rotateHookSecret(r.Context(), id); s.appErr(w, "rotate signing secret", err) {
		return
	}
	s.hookResponse(w, r, false)
}

type hookResult struct {
	JobID  int64 `json:"job_id,omitempty"`
	Queued bool  `json:"queued,omitempty"`
	// Ignored is why a push started no deploy: it was not to the branch the
	// app builds, for example.
	Ignored string `json:"ignored,omitempty"`
}

// hook is called by a Git host on a push. It has no login: the secret in the
// URL is the credential, and a wrong one looks like a missing app.
func (s *Server) hook(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if ok, err := s.store.CheckHookToken(r.Context(), id, r.PathValue("token")); err != nil {
		s.internalError(w, "check hook", err)
		return
	} else if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	// The body is read first: a signature is over exactly these bytes.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPushBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "the push payload is too large")
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "hook", err) {
		return
	}
	secret, err := s.hookSecret(r.Context(), id)
	if s.appErr(w, "hook", err) {
		return
	}
	signing, err := s.store.HookSigning(r.Context(), id)
	if s.appErr(w, "hook", err) {
		return
	}
	signed, err := checkSignature(r.Header, body, secret)
	if err != nil {
		s.logger.Warn("push refused", "app", id, "why", err)
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if !signed && signing.Required {
		writeError(w, http.StatusUnauthorized, "this app only accepts signed pushes: give the Git host the signing secret")
		return
	}
	builds, err := s.deploy.HasBuild(app)
	if s.appErr(w, "hook", err) {
		return
	}
	if !builds {
		writeError(w, http.StatusBadRequest, "no service of this app builds from Git")
		return
	}
	push, ignore, err := parsePush(r.Header, body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if ignore != "" {
		writeJSON(w, http.StatusOK, hookResult{Ignored: ignore})
		return
	}
	job, queued, err := s.deploy.DeployHook(r.Context(), id, push)
	var skipped *deploy.Ignored
	if errors.As(err, &skipped) {
		s.logger.Info("push ignored", "app", id, "why", skipped.Reason)
		writeJSON(w, http.StatusOK, hookResult{Ignored: skipped.Reason})
		return
	}
	if s.appErr(w, "hook", err) {
		return
	}
	s.logger.Info("app deploy started by a push", "app", id, "job", job.ID, "queued", queued)
	writeJSON(w, http.StatusAccepted, hookResult{JobID: job.ID, Queued: queued})
}

func (s *Server) getAlerts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.deploy.Alerts(r.Context(), id)
	if s.appErr(w, "get alerts", err) {
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) setAlerts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	v, err := s.deploy.SetAlerts(r.Context(), id, strings.TrimSpace(req.URL))
	if s.appErr(w, "set alerts", err) {
		return
	}
	s.logger.Info("alerts set", "cluster", id, "enabled", v.Enabled)
	writeJSON(w, http.StatusOK, v)
}

// testAlerts sends a message to the saved webhook. A refusal by the webhook is
// a result, not a server error.
func (s *Server) testAlerts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := s.deploy.TestAlert(r.Context(), id)
	var pre *store.Precondition
	if err != nil && (errors.Is(err, store.ErrNotFound) || errors.As(err, &pre)) {
		s.appErr(w, "test alerts", err)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// saveSpec stores a changed spec of an app: in the sync repository first when
// Git sync owns the app, otherwise for the app alone or for every environment.
// It reports that it has answered with an error.
func (s *Server) saveSpec(w http.ResponseWriter, r *http.Request, app store.App, sp spec.Spec, all bool, base string) bool {
	if app.Environment == "" && s.gitsync.Active(r.Context()) {
		// The repository is the source: the change is committed to it first.
		err := s.gitsync.EditApp(r.Context(), app, sp, base, func(ctx context.Context) error {
			return s.deploy.Update(ctx, app, sp)
		})
		return s.gitWriteErr(w, err) || s.appErr(w, "update app", err)
	}
	if all {
		sp.Name = app.Name
		_, err := s.deploy.UpdateAll(r.Context(), app, sp)
		return s.appErr(w, "update app", err)
	}
	return s.appErr(w, "update app", s.deploy.Update(r.Context(), app, sp))
}

// scaleApp changes the replicas and size of services of one app, and can
// deploy the change. In an environment the change is an override of that
// environment, so the other environments keep their own.
func (s *Server) scaleApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Services map[string]struct {
			Replicas int       `json:"replicas"`
			Size     spec.Size `json:"size"`
		} `json:"services"`
		Base   string `json:"base"`
		Deploy bool   `json:"deploy"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || len(req.Services) == 0 {
		writeError(w, http.StatusBadRequest, "services: say which services to scale")
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "scale app", err) || !s.confirmed(w, r, app) {
		return
	}
	if app.Status == store.AppDeploying {
		writeError(w, http.StatusConflict, "the app is being deployed; wait for that to finish")
		return
	}
	raw, err := s.deploy.RawSpec(app)
	if s.appErr(w, "scale app", err) {
		return
	}
	// Work on the public form, the one the editor saves: secrets stay with
	// minikloud and are merged back.
	text, err := spec.MarshalPublic(raw)
	if s.appErr(w, "scale app", err) {
		return
	}
	sp, err := spec.Parse(text)
	if s.appErr(w, "scale app", err) {
		return
	}
	for name, ch := range req.Services {
		svc, ok := sp.Services[name]
		if !ok {
			writeError(w, http.StatusBadRequest, "there is no service "+name)
			return
		}
		if ch.Replicas < 1 || ch.Replicas > 100 {
			writeError(w, http.StatusBadRequest, name+": replicas must be between 1 and 100")
			return
		}
		if ch.Size == "" {
			ch.Size = svc.Size
		}
		if _, ok := ch.Size.Preset(); !ok {
			writeError(w, http.StatusBadRequest, name+": unknown size "+string(ch.Size))
			return
		}
		if svc.Schedule != "" && ch.Replicas != 1 {
			writeError(w, http.StatusBadRequest, name+" runs on a schedule, so it has one replica")
			return
		}
		if app.Environment == "" {
			svc.Replicas, svc.Size = ch.Replicas, ch.Size
			sp.Services[name] = svc
			continue
		}
		if sp.Envs == nil {
			sp.Envs = map[string]spec.Override{}
		}
		o := sp.Envs[app.Environment]
		if o.Services == nil {
			o.Services = map[string]spec.ServiceOverride{}
		}
		so := o.Services[name]
		so.Replicas, so.Size = ch.Replicas, ch.Size
		o.Services[name] = so
		sp.Envs[app.Environment] = o
	}
	sp, err = s.checkResources(r.Context(), sp)
	if err != nil {
		writeError(w, http.StatusBadRequest, "spec: "+err.Error())
		return
	}
	if s.saveSpec(w, r, app, sp, false, req.Base) {
		return
	}
	s.logger.Info("app scaled", "app", id)
	out := struct {
		App appView  `json:"app"`
		Job *jobView `json:"job,omitempty"`
	}{}
	if req.Deploy {
		job, err := s.deploy.Deploy(r.Context(), id)
		if s.appErr(w, "deploy app", err) {
			return
		}
		jv := toJobView(job)
		out.Job = &jv
	}
	app, err = s.store.App(r.Context(), id)
	if s.appErr(w, "scale app", err) {
		return
	}
	out.App, err = s.appView(r.Context(), app, true)
	if s.appErr(w, "scale app", err) {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

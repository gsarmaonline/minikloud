package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"minikloud/internal/deploy"
	"minikloud/internal/gitsync"
	"minikloud/internal/store"
)

// Option changes how New builds the server.
type Option func(*Server)

// WithGitSync uses a git sync service that the caller also runs.
func WithGitSync(g *gitsync.Service) Option { return func(s *Server) { s.gitsync = g } }

func (s *Server) gitsyncErr(w http.ResponseWriter, op string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, gitsync.ErrInvalid):
		writeError(w, http.StatusBadRequest, errText(err))
	default:
		// The run recorded the reason; a person asking for it now gets it too.
		s.logger.Warn("git sync: "+op, "err", err)
		writeError(w, http.StatusBadGateway, err.Error())
	}
	return true
}

// errText drops the prefix the service adds to errors for people.
func errText(err error, prefix ...string) string {
	msg := err.Error()
	if len(prefix) == 0 {
		prefix = []string{"invalid: "}
	}
	for _, p := range prefix {
		if len(msg) > len(p) && msg[:len(p)] == p {
			return msg[len(p):]
		}
	}
	return msg
}

// approval is a resource change that sync does not make on its own: it would
// destroy or replace something that holds data, and waits for a person.
type approval struct {
	App      string `json:"app"`
	Resource string `json:"resource"`
	Message  string `json:"message"`
}

type gitSyncView struct {
	gitsync.Config
	AwaitingApproval []approval `json:"awaiting_approval"`
}

func (s *Server) gitSyncView(r *http.Request) (gitSyncView, error) {
	c, err := s.gitsync.Config(r.Context())
	if err != nil {
		return gitSyncView{}, err
	}
	secret, err := s.gitsync.HookSecret(r.Context())
	if err != nil {
		return gitSyncView{}, err
	}
	c.HookPath, c.HookSecret = "/api/git-sync/hook/"+secret, secret
	v := gitSyncView{Config: c, AwaitingApproval: []approval{}}
	recs, err := s.deploy.Resources(r.Context(), "")
	if err != nil {
		return gitSyncView{}, err
	}
	for _, rec := range recs {
		if rec.Status == store.ResourceFailed && strings.Contains(rec.Message, "allowing resource changes") {
			v.AwaitingApproval = append(v.AwaitingApproval, approval{App: rec.App, Resource: rec.Name, Message: rec.Message})
		}
	}
	return v, nil
}

func (s *Server) getGitSync(w http.ResponseWriter, r *http.Request) {
	v, err := s.gitSyncView(r)
	if err != nil {
		s.internalError(w, "git sync", err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) setGitSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo   string  `json:"repo"`
		Branch string  `json:"branch"`
		Mode   string  `json:"mode"`
		Prune  bool    `json:"prune"`
		Token  *string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if s.gitsyncErr(w, "save", s.gitsync.Save(r.Context(), gitsync.Settings{Repo: req.Repo, Branch: req.Branch, Mode: req.Mode, Prune: req.Prune, Token: req.Token})) {
		return
	}
	s.gitsync.Trigger()
	s.getGitSync(w, r)
}

func (s *Server) gitSyncExport(w http.ResponseWriter, r *http.Request) {
	g, err := s.store.GitSync(r.Context())
	if err != nil {
		s.internalError(w, "git sync", err)
		return
	}
	if g.Mode != store.GitSyncExport {
		writeError(w, http.StatusBadRequest, "turn on export first")
		return
	}
	rep, err := s.gitsync.Export(r.Context())
	if s.gitsyncErr(w, "export", err) {
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) gitSyncPlan(w http.ResponseWriter, r *http.Request) {
	rep, err := s.gitsync.Plan(r.Context())
	if s.gitsyncErr(w, "plan", err) {
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) gitSyncApply(w http.ResponseWriter, r *http.Request) {
	g, err := s.store.GitSync(r.Context())
	if err != nil {
		s.internalError(w, "git sync", err)
		return
	}
	if g.Mode != store.GitSyncSync {
		writeError(w, http.StatusBadRequest, "turn on sync first")
		return
	}
	rep, err := s.gitsync.Apply(r.Context())
	if err != nil {
		// A run with items to show: the page reads them from the report.
		if len(rep.Items) > 0 {
			writeJSON(w, http.StatusConflict, rep)
			return
		}
		s.gitsyncErr(w, "apply", err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) rotateGitSyncHook(w http.ResponseWriter, r *http.Request) {
	if _, err := s.gitsync.RotateHookSecret(r.Context()); err != nil {
		s.internalError(w, "git sync", err)
		return
	}
	s.getGitSync(w, r)
}

// gitSyncHook is called by the Git host on a push to the sync repository. It
// only asks for a run: what is applied is what the repository holds.
func (s *Server) gitSyncHook(w http.ResponseWriter, r *http.Request) {
	secret, ok := s.gitsync.CheckHook(r.Context(), r.PathValue("token"))
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPushBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "the push payload is too large")
		return
	}
	// A signature that is there must be right; the URL already holds a secret.
	if signed, err := checkSignature(r.Header, body, secret); signed && err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	g, err := s.store.GitSync(r.Context())
	if err != nil {
		s.internalError(w, "git sync", err)
		return
	}
	ignore := func(why string) { writeJSON(w, http.StatusOK, hookResult{Ignored: why}) }
	if g.Mode != store.GitSyncSync {
		ignore("git sync is not in sync mode, so a push is not applied")
		return
	}
	push, why, err := parsePush(r.Header, body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if why != "" {
		ignore(why)
		return
	}
	if push != nil {
		if push.Tag != "" || (push.Branch != "" && push.Branch != g.Branch) {
			ignore("the sync repository follows " + g.Branch)
			return
		}
		if len(push.Repos) > 0 && !sameRepo(g.Repo, push.Repos) {
			ignore("this push is for another repository")
			return
		}
	}
	s.gitsync.Trigger()
	writeJSON(w, http.StatusAccepted, map[string]bool{"queued": true})
}

func sameRepo(configured string, pushed []string) bool {
	want := deploy.NormalizeRepo(configured)
	for _, p := range pushed {
		if deploy.NormalizeRepo(p) == want {
			return true
		}
	}
	return false
}

// gitWriteErr reports a failed change to the sync repository. Errors from
// the change itself are left for the caller.
func (s *Server) gitWriteErr(w http.ResponseWriter, err error) bool {
	var push *gitsync.PushError
	switch {
	case err == nil:
		return false
	case errors.Is(err, gitsync.ErrConflict):
		writeError(w, http.StatusConflict, errText(err, "conflict: "))
	case errors.Is(err, gitsync.ErrInvalid):
		writeError(w, http.StatusBadRequest, errText(err, "invalid: "))
	case errors.As(err, &push):
		s.logger.Warn("git sync: write", "err", err)
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		return false
	}
	return true
}

// clusterChange makes a change to the settings of a cluster. While sync is on
// it is committed to the repository too.
func (s *Server) clusterChange(ctx context.Context, clusterID int64, change func(context.Context) error) error {
	if s.gitsync.Active(ctx) {
		return s.gitsync.EditCluster(ctx, clusterID, change)
	}
	return change(ctx)
}

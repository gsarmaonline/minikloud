package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"minikloud/internal/cloud"
	"minikloud/internal/store"
)

type importView struct {
	ID         int64              `json:"id"`
	AccountID  int64              `json:"account_id"`
	Account    string             `json:"account"`
	Kind       string             `json:"kind"`
	Name       string             `json:"name"`
	Region     string             `json:"region"`
	Tags       map[string]string  `json:"tags"`
	Details    map[string]string  `json:"details"`
	Nodes      []store.ImportNode `json:"nodes"`
	Status     string             `json:"status"`
	Message    string             `json:"message,omitempty"`
	ImportedAt time.Time          `json:"imported_at"`
	SyncedAt   time.Time          `json:"synced_at"`
}

func importKind(w http.ResponseWriter, kind string) bool {
	if !slices.Contains(cloud.ImportKinds, kind) {
		writeError(w, http.StatusBadRequest, "kind is one of: "+strings.Join(cloud.ImportKinds, ", "))
		return false
	}
	return true
}

func (s *Server) listImports(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if !importKind(w, kind) {
		return
	}
	s.writeImports(w, r, kind)
}

func (s *Server) writeImports(w http.ResponseWriter, r *http.Request, kind string) {
	all, err := s.store.CloudImports(r.Context(), kind)
	if err != nil {
		s.internalError(w, "list imports", err)
		return
	}
	out := make([]importView, 0, len(all))
	for _, c := range all {
		out = append(out, toImportView(c))
	}
	writeJSON(w, http.StatusOK, out)
}

func toImportView(c store.CloudImport) importView {
	nodes := c.Nodes
	if nodes == nil {
		nodes = []store.ImportNode{}
	}
	return importView{Nodes: nodes, ID: c.ID, AccountID: c.AccountID, Account: c.Account, Kind: c.Kind, Name: c.Name, Region: c.Region,
		Tags: c.Tags, Details: c.Details, Status: c.Status, Message: c.Message, ImportedAt: c.ImportedAt, SyncedAt: c.SyncedAt}
}

// discoverImports lists what an account has of a kind, to pick from.
func (s *Server) discoverImports(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	kind := r.URL.Query().Get("kind")
	if !ok || !importKind(w, kind) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	items, warning, err := s.cloud.Discover(ctx, id, kind)
	if s.nodeErr(w, "discover", err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "warning": warning})
}

func (s *Server) createImports(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID int64    `json:"account_id"`
		Kind      string   `json:"kind"`
		IDs       []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<17)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !importKind(w, req.Kind) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	n, err := s.cloud.Import(ctx, req.AccountID, req.Kind, req.IDs)
	if s.nodeErr(w, "import", err) {
		return
	}
	s.logger.Info("imported from cloud", "kind", req.Kind, "account", req.AccountID, "count", n)
	writeJSON(w, http.StatusCreated, map[string]int{"imported": n})
}

func (s *Server) refreshImports(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if !importKind(w, kind) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if err := s.cloud.RefreshImports(ctx, kind); err != nil {
		s.internalError(w, "refresh imports", err)
		return
	}
	s.writeImports(w, r, kind)
}

// importedClusterApps lists what runs in an imported cluster, live.
func (s *Server) importedClusterApps(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	apps, err := s.cloud.ClusterApps(ctx, id)
	if s.nodeErr(w, "cluster apps", err) {
		return
	}
	writeJSON(w, http.StatusOK, apps)
}

func (s *Server) importedClusterLogs(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	q := r.URL.Query()
	logs, err := s.cloud.ClusterLogs(ctx, id, q.Get("namespace"), q.Get("pod"), q.Get("container"))
	if s.nodeErr(w, "cluster logs", err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
}

// forgetImport takes an import out of minikloud. Nothing happens at the provider.
func (s *Server) forgetImport(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.nodeErr(w, "forget import", s.store.ForgetCloudImport(r.Context(), id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"minikloud/internal/cloud"
	"minikloud/internal/store"
)

type cloudAccountView struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Provider  string    `json:"provider"`
	ReadOnly  bool      `json:"read_only"`
	CreatedAt time.Time `json:"created_at"`
}

func toCloudAccountView(a store.CloudAccount) cloudAccountView {
	return cloudAccountView{ID: a.ID, Name: a.Name, Provider: a.Provider, ReadOnly: a.ReadOnly, CreatedAt: a.CreatedAt}
}

func (s *Server) listCloudAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.store.ListCloudAccounts(r.Context())
	if err != nil {
		s.internalError(w, "list cloud accounts", err)
		return
	}
	out := make([]cloudAccountView, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, toCloudAccountView(a))
	}
	writeJSON(w, http.StatusOK, out)
}

// createCloudAccount saves a provider token. The token is tried against the
// provider first, and is never returned.
func (s *Server) createCloudAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Provider string `json:"provider"`
		Token    string `json:"token"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	a, err := s.cloud.AddAccountAs(r.Context(), strings.TrimSpace(req.Name), strings.TrimSpace(req.Provider), strings.TrimSpace(req.Token), req.ReadOnly)
	if s.nodeErr(w, "create cloud account", err) {
		return
	}
	writeJSON(w, http.StatusCreated, toCloudAccountView(a))
}

// updateCloudAccount turns read-only on or off. Turning it off gives back the
// power to create and delete things, so it is confirmed with the account's name.
func (s *Server) updateCloudAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		ReadOnly *bool `json:"read_only"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil || req.ReadOnly == nil {
		writeError(w, http.StatusBadRequest, "send read_only, true or false")
		return
	}
	a, err := s.store.CloudAccount(r.Context(), id)
	if s.nodeErr(w, "update cloud account", err) {
		return
	}
	if a.ReadOnly && !*req.ReadOnly && r.URL.Query().Get("confirm") != a.Name {
		writeError(w, http.StatusConflict, "turning read-only off lets minikloud create and delete things in "+a.Name+": confirm by sending confirm="+a.Name)
		return
	}
	a, err = s.cloud.SetReadOnly(r.Context(), id, *req.ReadOnly)
	if s.nodeErr(w, "update cloud account", err) {
		return
	}
	s.logger.Info("cloud account read-only changed", "account", a.Name, "read_only", a.ReadOnly)
	writeJSON(w, http.StatusOK, toCloudAccountView(a))
}

func (s *Server) deleteCloudAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.nodeErr(w, "delete cloud account", s.store.DeleteCloudAccount(r.Context(), id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) cloudOptions(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	opts, err := s.cloud.Options(r.Context(), id)
	if s.nodeErr(w, "cloud options", err) {
		return
	}
	writeJSON(w, http.StatusOK, opts)
}

// provisionServers starts creating servers for a cluster. They cost money
// from the moment they exist, so the request names everything: account,
// count, size and place.
func (s *Server) provisionServers(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		AccountID int64 `json:"account_id"`
		cloud.Request
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	job, err := s.cloud.Provision(r.Context(), id, req.AccountID, req.Request)
	if s.nodeErr(w, "provision servers", err) {
		return
	}
	s.logger.Info("cloud servers requested", "cluster", id, "count", req.Count, "size", req.Size, "location", req.Location)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

// destroyServer deletes a server minikloud created, and its node.
func (s *Server) destroyServer(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	if s.nodeErr(w, "destroy server", s.cloud.Destroy(r.Context(), id)) {
		return
	}
	s.logger.Info("cloud server destroyed", "node", id)
	w.WriteHeader(http.StatusNoContent)
}

// replaceServer makes a new server in the place of one that is gone or broken.
func (s *Server) replaceServer(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	job, err := s.cloud.Replace(r.Context(), id)
	if s.nodeErr(w, "replace server", err) {
		return
	}
	s.logger.Info("cloud server replaced", "node", id)
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

// adoptCluster makes Terraform manage the servers of a cluster that were made
// through the provider's API.
func (s *Server) adoptCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	job, err := s.cloud.Adopt(r.Context(), id)
	if s.nodeErr(w, "adopt servers", err) {
		return
	}
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

// exportTerraform returns the Terraform files of a cluster's servers as a zip:
// the configuration minikloud runs, and a backend block for its state.
func (s *Server) exportTerraform(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, err := s.store.Cluster(r.Context(), id)
	if s.nodeErr(w, "export terraform", err) {
		return
	}
	files, err := s.cloud.Export(r.Context(), id, s.stateAddress(r, cloud.StateName(c.Name)))
	if s.nodeErr(w, "export terraform", err) {
		return
	}
	s.writeZip(w, cloud.StateName(c.Name)+"-terraform.zip", files)
}

// writeZip sends files as a download.
func (s *Server) writeZip(w http.ResponseWriter, name string, files map[string]string) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f, err := zw.Create(n)
		if err == nil {
			_, err = io.WriteString(f, files[n])
		}
		if err != nil {
			s.internalError(w, "export terraform", err)
			return
		}
	}
	if err := zw.Close(); err != nil {
		s.internalError(w, "export terraform", err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(buf.Bytes())
}

type cloudStatusView struct {
	ClusterID  int64      `json:"cluster_id"`
	AccountID  int64      `json:"account_id"`
	Size       string     `json:"size"`
	Location   string     `json:"location"`
	Wanted     int        `json:"wanted"`
	Actual     int        `json:"actual"`
	Status     string     `json:"status"`
	Message    string     `json:"message"`
	Attempts   int        `json:"attempts"`
	Working    bool       `json:"working"`
	NextTry    *time.Time `json:"next_attempt,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
	Provider   string     `json:"provider"`
	// Driver is how the servers are managed: "native" or "terraform".
	Driver string `json:"driver"`
	// State is the Terraform state of a cluster managed with Terraform.
	State       string `json:"state,omitempty"`
	StateLocked bool   `json:"state_locked,omitempty"`
	CanAdopt    bool   `json:"can_adopt"`
	CanExport   bool   `json:"can_export"`
}

// cloudStatus says what a cluster's cloud servers should be, and how they are.
func (s *Server) cloudStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	st, err := s.cloud.Status(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "minikloud was never asked to make servers for this cluster")
		return
	}
	if err != nil {
		s.internalError(w, "cloud status", err)
		return
	}
	v := cloudStatusView{ClusterID: id, AccountID: st.AccountID, Size: st.Size, Location: st.Location, Wanted: st.Count,
		Actual: st.Actual, Status: st.Status, Message: st.Message, Attempts: st.Attempts, Working: st.Working,
		Provider: st.Provider, Driver: st.Driver, CanAdopt: st.CanAdopt, CanExport: st.CanExport}
	if st.Driver == cloud.DriverTerraform {
		if c, err := s.store.Cluster(r.Context(), id); err == nil {
			v.State = cloud.StateName(c.Name)
			if t, err := s.tfstate.Get(r.Context(), v.State); err == nil {
				v.StateLocked = t.Locked()
			}
		}
	}
	if st.Status == store.CloudPending && !st.Working {
		v.NextTry = &st.NextAttempt
	}
	if !st.ObservedAt.IsZero() && st.ObservedAt.Unix() > 0 {
		v.ObservedAt = &st.ObservedAt
	}
	writeJSON(w, http.StatusOK, v)
}

// reconcileCloud makes a cluster's servers what they should be now, and tries
// again even when minikloud had stopped trying.
func (s *Server) reconcileCloud(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	job, err := s.cloud.Reconcile(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "minikloud was never asked to make servers for this cluster")
		return
	}
	if s.nodeErr(w, "reconcile cloud servers", err) {
		return
	}
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

// tailscaleStatus says whether an auth key for new servers is saved. The key
// itself is never sent back.
func (s *Server) tailscaleStatus(w http.ResponseWriter, r *http.Request) {
	ok, err := s.cloud.TailscaleConfigured(r.Context())
	if s.nodeErr(w, "tailscale", err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"configured": ok})
}

func (s *Server) setTailscaleKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuthKey string `json:"auth_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.AuthKey) == "" {
		writeError(w, http.StatusBadRequest, "auth_key: paste a Tailscale auth key")
		return
	}
	if !cloud.ValidTailscaleKey(strings.TrimSpace(req.AuthKey)) {
		writeError(w, http.StatusBadRequest, "auth_key: that is not a Tailscale auth key; it starts with tskey-auth-")
		return
	}
	if s.nodeErr(w, "tailscale", s.cloud.SetTailscaleKey(r.Context(), strings.TrimSpace(req.AuthKey))) {
		return
	}
	s.logger.Info("tailscale auth key saved")
	writeJSON(w, http.StatusOK, map[string]bool{"configured": true})
}

func (s *Server) deleteTailscaleKey(w http.ResponseWriter, r *http.Request) {
	if s.nodeErr(w, "tailscale", s.cloud.SetTailscaleKey(r.Context(), "")) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

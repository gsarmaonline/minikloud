package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"minikloud/internal/cloud"
	"minikloud/internal/nodes"
	"minikloud/internal/store"
)

type nodeView struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
	// PublicHost is the public address of a server that is reached on the
	// tailnet at Host.
	PublicHost         string          `json:"public_host,omitempty"`
	Port               int             `json:"port"`
	Username           string          `json:"username"`
	AuthMethod         string          `json:"auth_method"`
	Status             string          `json:"status"`
	LastError          string          `json:"last_error,omitempty"`
	LastCheckedAt      *time.Time      `json:"last_checked_at"`
	HostKeyFingerprint string          `json:"host_key_fingerprint,omitempty"`
	Facts              store.NodeFacts `json:"facts"`
	// Warnings are problems with the node that do not stop it working yet.
	Warnings  []string  `json:"warnings"`
	CreatedAt time.Time `json:"created_at"`
	ClusterID *int64    `json:"cluster_id"`
	K3s       k3sView   `json:"k3s"`
	LastJobID *int64    `json:"last_job_id"`
	// Cloud is true for a server minikloud created at a cloud provider; it can
	// be destroyed, and deleting its record alone would leave it billing.
	Cloud bool `json:"cloud"`
}

type k3sView struct {
	Role    string `json:"role"`
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
}

func toNodeView(n store.Node) nodeView {
	v := nodeView{
		ID: n.ID, Name: n.Name, Host: n.Host, PublicHost: n.PublicHost, Port: n.Port, Username: n.Username, AuthMethod: n.AuthMethod,
		Status: n.Status, LastError: n.LastError, LastCheckedAt: n.LastCheckedAt,
		Facts: n.Facts, CreatedAt: n.CreatedAt, ClusterID: n.ClusterID, Cloud: n.Cloud,
		K3s: k3sView{Role: n.K3sRole, Status: n.K3sStatus, Version: n.K3sVersion},
	}
	v.Warnings = []string{}
	if n.Facts.LowDisk() {
		v.Warnings = append(v.Warnings, fmt.Sprintf(
			"Only %d GB of disk is free (of %d GB). k3s and the platform need about %d GB; with less, the kubelet evicts pods when the disk fills.",
			n.Facts.DiskFreeMB/1024, n.Facts.DiskTotalMB/1024, store.RecommendedFreeDiskMB/1024))
	}
	if n.HostKey != "" {
		if k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(n.HostKey)); err == nil {
			v.HostKeyFingerprint = ssh.FingerprintSHA256(k)
		}
	}
	return v
}

var nodeNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (s *Server) sshKey(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"public_key":  s.nodes.PublicKey(),
		"fingerprint": s.nodes.Fingerprint(),
	})
}

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.internalError(w, "list nodes", err)
		return
	}
	jobs, err := s.store.LatestJobIDs(r.Context())
	if err != nil {
		s.internalError(w, "list jobs", err)
		return
	}
	out := make([]nodeView, 0, len(nodes))
	for _, n := range nodes {
		v := toNodeView(n)
		if j, ok := jobs[n.ID]; ok {
			v.LastJobID = &j
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// authRequest is how a client chooses the SSH login for a node. Secrets are
// write-only: they are sealed before storage and never returned.
type authRequest struct {
	// AuthMethod: "minikloud_key" (default), "password", or "private_key".
	AuthMethod string `json:"auth_method"`
	Password   string `json:"password"`    // for "password"
	PrivateKey string `json:"private_key"` // for "private_key"
	Passphrase string `json:"passphrase"`  // optional, for "private_key"
	// InstallPassword, with "minikloud_key", logs in once to install the
	// minikloud key. It is never stored.
	InstallPassword string `json:"install_password"`
}

func (a *authRequest) normalize() {
	if a.AuthMethod == "" {
		a.AuthMethod = store.AuthMinikloudKey
	}
}

func (a authRequest) credentials() nodes.Credentials {
	return nodes.Credentials{Password: a.Password, PrivateKey: a.PrivateKey, Passphrase: a.Passphrase}
}

// sealAuth validates the auth request and seals its secret. On a
// validation error it writes a 400 and returns ok=false.
func (s *Server) sealAuth(w http.ResponseWriter, a authRequest) (secret []byte, ok bool) {
	if err := nodes.ValidateCredentials(a.AuthMethod, a.credentials()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	secret, err := s.nodes.SealCredentials(a.AuthMethod, a.credentials())
	if err != nil {
		s.internalError(w, "seal credentials", err)
		return nil, false
	}
	return secret, true
}

func validUsername(u string) bool {
	return u != "" && !strings.ContainsAny(u, " @:")
}

func (s *Server) createNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		authRequest
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Host = strings.TrimSpace(req.Host)
	req.Username = strings.TrimSpace(req.Username)
	req.normalize()
	if req.Port == 0 {
		req.Port = 22
	}
	switch {
	case !nodeNameRe.MatchString(req.Name):
		writeError(w, http.StatusBadRequest, "name must be 1-63 lowercase letters, digits, or hyphens")
		return
	case req.Host == "" || strings.ContainsAny(req.Host, " /@"):
		writeError(w, http.StatusBadRequest, "host must be a hostname or IP address")
		return
	case req.Port < 1 || req.Port > 65535:
		writeError(w, http.StatusBadRequest, "port must be between 1 and 65535")
		return
	case !validUsername(req.Username):
		writeError(w, http.StatusBadRequest, "username is required")
		return
	}
	secret, ok := s.sealAuth(w, req.authRequest)
	if !ok {
		return
	}

	node, err := s.store.CreateNode(r.Context(), store.Node{
		Name: req.Name, Host: req.Host, Port: req.Port, Username: req.Username,
		AuthMethod: req.AuthMethod, AuthSecret: secret,
	})
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "a node with this name already exists")
		return
	}
	if err != nil {
		s.internalError(w, "create node", err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	if req.AuthMethod == store.AuthMinikloudKey && req.InstallPassword != "" {
		if err := s.nodes.InstallKey(ctx, node.ID, req.InstallPassword); err != nil {
			// Keep the node; record why it cannot be reached yet.
			_ = s.store.RecordNodeCheck(ctx, node.ID, store.NodeCheck{
				Status: store.NodeOffline, LastError: "install key: " + err.Error(), CheckedAt: time.Now(),
			})
			node, _ = s.store.Node(ctx, node.ID)
			writeJSON(w, http.StatusCreated, toNodeView(node))
			return
		}
	}

	checked, err := s.nodes.Check(ctx, node.ID)
	if err != nil {
		s.internalError(w, "check node", err)
		return
	}
	writeJSON(w, http.StatusCreated, toNodeView(checked))
}

// setNodeAuth changes the SSH login of a node and checks it right away.
func (s *Server) setNodeAuth(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	var req struct {
		Username string `json:"username"`
		authRequest
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.normalize()
	if !validUsername(req.Username) {
		writeError(w, http.StatusBadRequest, "username is required")
		return
	}
	secret, ok := s.sealAuth(w, req.authRequest)
	if !ok {
		return
	}
	node, err := s.store.Node(r.Context(), id)
	if s.nodeErr(w, "get node", err) {
		return
	}
	if node.K3sStatus == store.K3sInstalling || node.K3sStatus == store.K3sUninstalling {
		writeError(w, http.StatusConflict, store.ErrBusy.Error())
		return
	}
	if s.nodeErr(w, "set node auth", s.store.SetNodeAuth(r.Context(), id, req.Username, req.AuthMethod, secret)) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if req.AuthMethod == store.AuthMinikloudKey && req.InstallPassword != "" {
		if err := s.nodes.InstallKey(ctx, id, req.InstallPassword); err != nil {
			writeError(w, http.StatusBadGateway, "install key: "+err.Error())
			return
		}
	}
	checked, err := s.nodes.Check(ctx, id)
	if s.nodeErr(w, "check node", err) {
		return
	}
	writeJSON(w, http.StatusOK, toNodeView(checked))
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	node, err := s.store.Node(r.Context(), id)
	if s.nodeErr(w, "get node", err) {
		return
	}
	writeJSON(w, http.StatusOK, toNodeView(node))
}

func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	if n, err := s.store.Node(r.Context(), id); err == nil && n.Cloud {
		writeError(w, http.StatusConflict, "this server was created at a cloud provider and keeps costing money until it is destroyed: destroy it instead")
		return
	}
	if s.nodeErr(w, "delete node", s.store.DeleteNode(r.Context(), id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) checkNode(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	node, err := s.nodes.Check(r.Context(), id)
	if s.nodeErr(w, "check node", err) {
		return
	}
	writeJSON(w, http.StatusOK, toNodeView(node))
}

func (s *Server) installNodeKey(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.Password == "" {
		writeError(w, http.StatusBadRequest, "password is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.nodes.InstallKey(ctx, id, req.Password); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "node not found")
			return
		}
		writeError(w, http.StatusBadGateway, "install key: "+err.Error())
		return
	}
	node, err := s.nodes.Check(ctx, id)
	if s.nodeErr(w, "check node", err) {
		return
	}
	writeJSON(w, http.StatusOK, toNodeView(node))
}

func (s *Server) resetNodeHostKey(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	if s.nodeErr(w, "reset host key", s.store.ResetNodeHostKey(r.Context(), id)) {
		return
	}
	node, err := s.nodes.Check(r.Context(), id)
	if s.nodeErr(w, "check node", err) {
		return
	}
	writeJSON(w, http.StatusOK, toNodeView(node))
}

func nodeID(w http.ResponseWriter, r *http.Request) (int64, bool) { return pathID(w, r) }

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func (s *Server) setNodeCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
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
	if s.nodeErr(w, "set node cluster", s.store.SetNodeCluster(r.Context(), id, req.ClusterID)) {
		return
	}
	node, err := s.store.Node(r.Context(), id)
	if s.nodeErr(w, "get node", err) {
		return
	}
	writeJSON(w, http.StatusOK, toNodeView(node))
}

func (s *Server) installK3s(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	job, err := s.nodes.StartK3sInstall(r.Context(), id)
	if s.nodeErr(w, "start k3s install", err) {
		return
	}
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

func (s *Server) uninstallK3s(w http.ResponseWriter, r *http.Request) {
	id, ok := nodeID(w, r)
	if !ok {
		return
	}
	job, err := s.nodes.StartK3sUninstall(r.Context(), id)
	if s.nodeErr(w, "start k3s uninstall", err) {
		return
	}
	writeJSON(w, http.StatusAccepted, toJobView(job))
}

// nodeErr writes an error response if err is non-nil and reports whether it did.
func (s *Server) nodeErr(w http.ResponseWriter, op string, err error) bool {
	var pre *store.Precondition
	var api *cloud.APIError
	switch {
	case err == nil:
		return false
	case errors.As(err, &api):
		// The provider refused: its words are the useful part.
		writeError(w, http.StatusBadGateway, "the cloud provider said: "+api.Message)
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "that name is already used")
	case errors.Is(err, store.ErrPlatformBusy):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.As(err, &pre),
		errors.Is(err, store.ErrBusy),
		errors.Is(err, store.ErrK3sPresent),
		errors.Is(err, store.ErrNoCluster),
		errors.Is(err, store.ErrClusterInUse):
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.internalError(w, op, err)
	}
	return true
}

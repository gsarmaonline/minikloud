package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"minikloud/internal/backend"
	"minikloud/internal/nodes"
	"minikloud/internal/store"
)

type clusterView struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Kind is how the cluster is reached: "k3s" (built by minikloud from SSH
	// nodes) or "kubeconfig" (an existing cluster).
	Kind string `json:"kind"`
	// Tailscale: the servers are on the tailnet and reached there.
	Tailscale bool `json:"tailscale,omitempty"`
	// Issuer is the cert-manager ClusterIssuer of a kubeconfig cluster.
	Issuer string `json:"issuer,omitempty"`
	// Capabilities say what minikloud can do for this kind of cluster.
	Capabilities  backend.Capabilities `json:"capabilities"`
	ServerNodeID  *int64               `json:"server_node_id"`
	HasKubeconfig bool                 `json:"has_kubeconfig"`
	CreatedAt     time.Time            `json:"created_at"`
	NodeCount     int                  `json:"node_count"`
	// Nodes with k3s installed, by role.
	Servers int `json:"servers"`
	Agents  int `json:"agents"`
}

type clusterDetail struct {
	clusterView
	Nodes []nodeView `json:"nodes"`
	// Live view from the k3s server; nil when it cannot be asked.
	K8sNodes []nodes.K8sNode `json:"k8s_nodes"`
	K8sError string          `json:"k8s_error,omitempty"`
}

type jobView struct {
	ID         int64      `json:"id"`
	NodeID     *int64     `json:"node_id"`
	AppID      *int64     `json:"app_id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	Log        string     `json:"log"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func toJobView(j store.Job) jobView {
	return jobView{ID: j.ID, NodeID: j.NodeID, AppID: j.AppID, Kind: j.Kind, Status: j.Status, Log: j.Log,
		Error: j.Error, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt}
}

func toClusterView(c store.Cluster, all []store.Node) clusterView {
	v := clusterView{ID: c.ID, Name: c.Name, Kind: c.Kind, Tailscale: c.Tailscale, Issuer: c.Issuer, Capabilities: backend.CapabilitiesOf(c.Kind),
		ServerNodeID: c.ServerNodeID, HasKubeconfig: c.Kubeconfig != "", CreatedAt: c.CreatedAt}
	for _, n := range all {
		if n.ClusterID == nil || *n.ClusterID != c.ID {
			continue
		}
		v.NodeCount++
		if n.K3sStatus == store.K3sInstalled {
			switch n.K3sRole {
			case store.K3sServer:
				v.Servers++
			case store.K3sAgent:
				v.Agents++
			}
		}
	}
	return v
}

func (s *Server) listClusters(w http.ResponseWriter, r *http.Request) {
	clusters, err := s.store.ListClusters(r.Context())
	if err != nil {
		s.internalError(w, "list clusters", err)
		return
	}
	all, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.internalError(w, "list nodes", err)
		return
	}
	out := make([]clusterView, 0, len(clusters))
	for _, c := range clusters {
		out = append(out, toClusterView(c, all))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createCluster(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		// Kind is "k3s" (the default) or "kubeconfig", which registers an
		// existing cluster with the Kubeconfig it comes with.
		Kind       string `json:"kind"`
		Kubeconfig string `json:"kubeconfig"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<17)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !nodeNameRe.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "name must be 1-63 lowercase letters, digits, or hyphens")
		return
	}
	switch req.Kind {
	case "", store.KindK3s:
	case store.KindKubeconfig:
		s.createKubeconfigCluster(w, r, req.Name, req.Kubeconfig)
		return
	default:
		writeError(w, http.StatusBadRequest, `the kind of a cluster is "k3s" or "kubeconfig"`)
		return
	}
	token, err := nodes.NewClusterToken()
	if err != nil {
		s.internalError(w, "generate token", err)
		return
	}
	c, err := s.store.CreateCluster(r.Context(), req.Name, token)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "a cluster with this name already exists")
		return
	}
	if err != nil {
		s.internalError(w, "create cluster", err)
		return
	}
	writeJSON(w, http.StatusCreated, toClusterView(c, nil))
}

// createKubeconfigCluster registers an existing cluster. The kubeconfig is
// tried before anything is stored, so a wrong one is refused with the reason.
func (s *Server) createKubeconfigCluster(w http.ResponseWriter, r *http.Request, name, kubeconfig string) {
	if err := backend.ValidateKubeconfig(kubeconfig); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	summary, err := backend.Check(ctx, kubeconfig)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not use this kubeconfig: "+err.Error())
		return
	}
	sealed, err := backend.SealKubeconfig(s.box, kubeconfig)
	if err != nil {
		s.internalError(w, "seal kubeconfig", err)
		return
	}
	c, err := s.store.CreateKubeconfigCluster(r.Context(), name, sealed)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "a cluster with this name already exists")
		return
	}
	if err != nil {
		s.internalError(w, "create cluster", err)
		return
	}
	s.logger.Info("kubeconfig cluster registered", "cluster", c.Name, "summary", summary)
	writeJSON(w, http.StatusCreated, toClusterView(c, nil))
}

func (s *Server) getCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, err := s.store.Cluster(r.Context(), id)
	if s.nodeErr(w, "get cluster", err) {
		return
	}
	all, err := s.store.ListNodes(r.Context())
	if err != nil {
		s.internalError(w, "list nodes", err)
		return
	}
	jobs, err := s.store.LatestJobIDs(r.Context())
	if err != nil {
		s.internalError(w, "list jobs", err)
		return
	}

	d := clusterDetail{clusterView: toClusterView(c, all), Nodes: []nodeView{}}
	for _, n := range all {
		if n.ClusterID != nil && *n.ClusterID == id {
			v := toNodeView(n)
			if j, ok := jobs[n.ID]; ok {
				v.LastJobID = &j
			}
			d.Nodes = append(d.Nodes, v)
		}
	}

	if server, err := s.nodes.ServerNode(r.Context(), c); err == nil && c.Kind == store.KindK3s && server.K3sStatus == store.K3sInstalled {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		k8s, err := s.nodes.ClusterNodes(ctx, server)
		if err != nil {
			d.K8sError = err.Error()
		} else {
			d.K8sNodes = k8s
		}
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) deleteCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if s.nodeErr(w, "delete cluster", s.store.DeleteCluster(r.Context(), id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) clusterKubeconfig(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, err := s.store.Cluster(r.Context(), id)
	if s.nodeErr(w, "get cluster", err) {
		return
	}
	if c.Kind == store.KindKubeconfig {
		writeError(w, http.StatusNotFound, "this cluster came with its own kubeconfig, which minikloud keeps sealed and does not hand out")
		return
	}
	if c.Kubeconfig == "" {
		writeError(w, http.StatusNotFound, "no kubeconfig yet: install k3s on a node in this cluster")
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="`+c.Name+`.kubeconfig.yaml"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(c.Kubeconfig))
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := s.store.Job(r.Context(), id)
	if s.nodeErr(w, "get job", err) {
		return
	}
	writeJSON(w, http.StatusOK, toJobView(j))
}

package secretstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"minikloud/internal/store"
)

// OpenBaoOnCluster is the kind for the OpenBao that minikloud installs on a
// cluster as a platform add-on.
const OpenBaoOnCluster = "openbao-cluster"

const (
	baoComponent = "openbao"
	baoNamespace = "openbao"
	baoPod       = "openbao-0"
	baoService   = "openbao"
	baoPort      = 8200
	// clusterMount is the KV engine minikloud enables.
	clusterMount = "secret"
)

// Cluster is what the secret store needs of a cluster: to run commands on its
// server node, and to open connections to Services inside it.
// *nodes.Manager implements it.
type Cluster interface {
	RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error
	DialServer(ctx context.Context, clusterID int64, addr string) (net.Conn, error)
}

// setupMu lets one set-up of an OpenBao run at a time, whichever Service asks.
var setupMu sync.Mutex

// WithCluster lets the service set up and reach the OpenBao of a cluster.
func (s *Service) WithCluster(c Cluster) *Service {
	s.cluster = c
	return s
}

// ErrNotInstalled means the OpenBao add-on is not on the cluster.
var ErrNotInstalled = errors.New("OpenBao is not installed on this cluster: turn it on under Platform and apply the platform")

// ClusterStatus is how the OpenBao of one cluster is doing.
type ClusterStatus struct {
	Installed   bool `json:"installed"`
	Running     bool `json:"running"`
	Initialized bool `json:"initialized"`
	Sealed      bool `json:"sealed"`
	// Ready is true when minikloud can read and write secrets in it.
	Ready bool   `json:"ready"`
	Error string `json:"error,omitempty"`
}

func (s *Service) installed(ctx context.Context, clusterID int64) (bool, error) {
	comps, err := s.st.ClusterComponents(ctx, clusterID)
	if err != nil {
		return false, err
	}
	for _, c := range comps {
		if c.Component == baoComponent {
			return true, nil
		}
	}
	return false, nil
}

// execScript runs a command in the OpenBao pod. input, when given, is the first
// thing the command reads, and is never part of a command line. (The unseal
// command has no way to read a key from stdin, so the key goes in as the value
// of a write, key=-, which does.)
func (s *Service) execScript(command string, input string) string {
	pipe := ""
	if input != "" {
		pipe = fmt.Sprintf("printf '%%s\\n' '%s' | ", input)
	}
	return fmt.Sprintf("%skubectl -n %s exec -i %s -c openbao -- %s\n", pipe, baoNamespace, baoPod, command)
}

type baoState struct {
	Initialized bool `json:"initialized"`
	Sealed      bool `json:"sealed"`
}

// state asks the pod. running is false when there is no pod to ask yet.
func (s *Service) state(ctx context.Context, clusterID int64) (st baoState, running bool, err error) {
	if s.cluster == nil {
		return st, false, errors.New("minikloud cannot reach clusters")
	}
	var out bytes.Buffer
	// bao status exits 2 when sealed and prints its answer either way.
	script := "kubectl -n " + baoNamespace + " exec " + baoPod + " -c openbao -- bao status -format=json </dev/null 2>/dev/null\ntrue\n"
	if err := s.cluster.RunOnServer(ctx, clusterID, script, &out); err != nil {
		return st, false, err
	}
	if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &st) != nil {
		return st, false, nil
	}
	return st, true, nil
}

// Status reports on the OpenBao of a cluster without changing it.
func (s *Service) Status(ctx context.Context, clusterID int64) ClusterStatus {
	var out ClusterStatus
	ok, err := s.installed(ctx, clusterID)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if !ok {
		return out
	}
	out.Installed = true
	st, running, err := s.state(ctx, clusterID)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Running, out.Initialized, out.Sealed = running, st.Initialized, st.Sealed
	if k, err := s.st.ClusterOpenBao(ctx, clusterID); err == nil {
		out.Ready = running && !st.Sealed && k.Ready
	}
	return out
}

// Ensure makes the OpenBao of a cluster usable: initialised, unsealed, with a
// secrets engine. Every step is skipped when already done, so it is safe to
// run again and again.
func (s *Service) Ensure(ctx context.Context, clusterID int64) error {
	setupMu.Lock()
	defer setupMu.Unlock()

	ok, err := s.installed(ctx, clusterID)
	if err != nil {
		return err
	}
	if !ok {
		// The add-on was removed, and its data with it: the keys are of no use.
		_ = s.st.DeleteClusterOpenBao(ctx, clusterID)
		return ErrNotInstalled
	}
	st, running, err := s.state(ctx, clusterID)
	if err != nil {
		return err
	}
	if !running {
		return errors.New("OpenBao is not running yet")
	}
	keys, kerr := s.st.ClusterOpenBao(ctx, clusterID)
	if kerr != nil && !errors.Is(kerr, store.ErrNotFound) {
		return kerr
	}
	have := kerr == nil

	if !st.Initialized {
		if have {
			// Its data is gone (the volume was deleted): start again.
			_ = s.st.DeleteClusterOpenBao(ctx, clusterID)
		}
		if keys, err = s.initialize(ctx, clusterID); err != nil {
			return err
		}
	} else if !have {
		return errors.New("OpenBao on this cluster was initialised, but minikloud does not have its keys. Remove the add-on and add it again to start over")
	}

	if st.Sealed || !st.Initialized {
		key, err := s.box.Open(keys.UnsealKey)
		if err != nil {
			return err
		}
		if err := s.cluster.RunOnServer(ctx, clusterID, s.execScript("bao write sys/unseal key=-", string(key)), io.Discard); err != nil {
			return fmt.Errorf("unseal OpenBao: %w", err)
		}
	}
	if !keys.Ready {
		root, err := s.box.Open(keys.RootToken)
		if err != nil {
			return err
		}
		// The token is the first line the shell reads; the engine is made with it.
		enable := "exec 2>&1\n" + s.execScript(`sh -c 'read -r BAO_TOKEN; export BAO_TOKEN; bao secrets enable -path=`+clusterMount+` -version=2 kv'`, string(root))
		if err := s.cluster.RunOnServer(ctx, clusterID, enable, io.Discard); err != nil && !strings.Contains(err.Error(), "already in use") {
			return fmt.Errorf("enable the secrets engine: %w", err)
		}
		if err := s.st.SetClusterOpenBaoReady(ctx, clusterID); err != nil {
			return err
		}
	}
	return nil
}

// initialize makes a new OpenBao with one unseal key, and keeps the key and the
// root token sealed before doing anything else with them.
func (s *Service) initialize(ctx context.Context, clusterID int64) (store.ClusterOpenBao, error) {
	var out bytes.Buffer
	if err := s.cluster.RunOnServer(ctx, clusterID, s.execScript("bao operator init -key-shares=1 -key-threshold=1 -format=json </dev/null", ""), &out); err != nil {
		return store.ClusterOpenBao{}, fmt.Errorf("initialise OpenBao: %w", err)
	}
	var res struct {
		Keys      []string `json:"unseal_keys_b64"`
		RootToken string   `json:"root_token"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &res); err != nil || len(res.Keys) != 1 || res.RootToken == "" {
		return store.ClusterOpenBao{}, errors.New("OpenBao answered its initialisation in a form minikloud did not expect")
	}
	key, err := s.box.Seal([]byte(res.Keys[0]))
	if err != nil {
		return store.ClusterOpenBao{}, err
	}
	root, err := s.box.Seal([]byte(res.RootToken))
	if err != nil {
		return store.ClusterOpenBao{}, err
	}
	k := store.ClusterOpenBao{ClusterID: clusterID, UnsealKey: key, RootToken: root}
	if err := s.st.SaveClusterOpenBao(ctx, k); err != nil {
		return store.ClusterOpenBao{}, fmt.Errorf("OpenBao is initialised but its keys could not be saved: %w", err)
	}
	return k, nil
}

// serviceAddr finds host:port of the OpenBao Service.
func (s *Service) serviceAddr(ctx context.Context, clusterID int64) (string, error) {
	s.mu.Lock()
	e, ok := s.addrs[clusterID]
	s.mu.Unlock()
	if ok && time.Since(e.at) < 10*time.Minute {
		return e.addr, nil
	}
	var out bytes.Buffer
	script := fmt.Sprintf("exec 2>&1\nkubectl -n %s get service %s -o jsonpath='{.spec.clusterIP}'\n", baoNamespace, baoService)
	if err := s.cluster.RunOnServer(ctx, clusterID, script, &out); err != nil {
		return "", err
	}
	ip := strings.TrimSpace(out.String())
	if net.ParseIP(ip) == nil {
		return "", errors.New("the OpenBao service has no address yet")
	}
	addr := net.JoinHostPort(ip, fmt.Sprint(baoPort))
	s.mu.Lock()
	if s.addrs == nil {
		s.addrs = map[int64]cachedAddr{}
	}
	s.addrs[clusterID] = cachedAddr{addr, time.Now()}
	s.mu.Unlock()
	return addr, nil
}

type cachedAddr struct {
	addr string
	at   time.Time
}

// clusterBackend is the backend for the OpenBao of a cluster. It reaches the
// server through the cluster's server node, so OpenBao is never exposed.
func (s *Service) clusterBackend(ctx context.Context, clusterID int64) (Backend, error) {
	if s.cluster == nil {
		return nil, errors.New("minikloud cannot reach clusters")
	}
	keys, err := s.st.ClusterOpenBao(ctx, clusterID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !keys.Ready) {
		return nil, errors.New("OpenBao on the cluster is not set up yet")
	}
	if err != nil {
		return nil, err
	}
	root, err := s.box.Open(keys.RootToken)
	if err != nil {
		return nil, err
	}
	addr, err := s.serviceAddr(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	return &bao{
		addr: "http://" + addr, mount: clusterMount, token: string(root),
		http: s.clusterClient(clusterID),
		kind: OpenBaoOnCluster,
		// A restart seals it again: unseal it and go on.
		onSealed: func(ctx context.Context) error { return s.Ensure(ctx, clusterID) },
	}, nil
}

func (s *Service) clusterClient(clusterID int64) *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[clusterID]; ok {
		return c
	}
	if s.clients == nil {
		s.clients = map[int64]*http.Client{}
	}
	c := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return s.cluster.DialServer(ctx, clusterID, addr)
			},
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     60 * time.Second,
		},
	}
	s.clients[clusterID] = c
	return c
}

// Run keeps the OpenBao of every cluster usable: it sets up a new one and
// unseals one that restarted.
func (s *Service) Run(ctx context.Context, interval time.Duration, logger *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		clusters, err := s.st.ListClusters(ctx)
		if err == nil {
			for _, c := range clusters {
				if ok, err := s.installed(ctx, c.ID); err != nil || !ok {
					if err == nil {
						_ = s.st.DeleteClusterOpenBao(ctx, c.ID)
					}
					continue
				}
				cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				if err := s.Ensure(cctx, c.ID); err != nil {
					logger.Warn("openbao", "cluster", c.Name, "err", err)
				}
				cancel()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

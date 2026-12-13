package nodes

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"minikloud/internal/store"
)

const (
	installTimeout = 15 * time.Minute
	readyTimeout   = 3 * time.Minute
	k3sAPIPort     = "6443"
)

// NewClusterToken returns a random k3s join token.
func NewClusterToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// StartK3sInstall begins installing k3s on a node in the background. The
// first node of a cluster becomes its server; later nodes join as agents.
func (m *Manager) StartK3sInstall(ctx context.Context, nodeID int64) (store.Job, error) {
	job, role, err := m.store.StartK3sInstall(ctx, nodeID)
	if err != nil {
		return store.Job{}, err
	}
	go m.runJob(job, func(ctx context.Context, log io.Writer) error {
		return m.installK3s(ctx, log, nodeID, role)
	}, func(ctx context.Context, err error) {
		if err != nil {
			_ = m.store.SetNodeK3s(ctx, nodeID, role, store.K3sFailed, "")
		}
	})
	return job, nil
}

// StartK3sUninstall begins removing k3s from a node in the background.
func (m *Manager) StartK3sUninstall(ctx context.Context, nodeID int64) (store.Job, error) {
	job, err := m.store.StartK3sUninstall(ctx, nodeID)
	if err != nil {
		return store.Job{}, err
	}
	go m.runJob(job, func(ctx context.Context, log io.Writer) error {
		return m.uninstallK3s(ctx, log, nodeID)
	}, func(ctx context.Context, err error) {
		if err != nil {
			node, _ := m.store.Node(ctx, nodeID)
			_ = m.store.SetNodeK3s(ctx, nodeID, node.K3sRole, store.K3sFailed, node.K3sVersion)
		}
	})
	return job, nil
}

// kubectlOnServer lets scripts call plain kubectl: k3s ships it as a
// subcommand, and its symlink is not on the PATH that sudo gives a script.
const kubectlOnServer = "kubectl() { k3s kubectl \"$@\"; }\n"

// RunOnServer runs a root shell script on the k3s server node of a cluster,
// streaming its output to log. The script may call kubectl, and should merge
// stderr into stdout (exec 2>&1); on failure its last output line is the error.
func (m *Manager) RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error {
	c, err := m.store.Cluster(ctx, clusterID)
	if err != nil {
		return err
	}
	server, err := m.ServerNode(ctx, c)
	if err != nil {
		return fmt.Errorf("cluster %s has no k3s server", c.Name)
	}
	// One connection per cluster is kept and shared: logging in takes longer
	// than most of the commands the pages run.
	client, err := m.tunnel(ctx, clusterID)
	if err != nil {
		return err
	}
	return m.runScript(ctx, client, server, kubectlOnServer+script, log)
}

// ServerNode returns the k3s server node of a cluster.
func (m *Manager) ServerNode(ctx context.Context, c store.Cluster) (store.Node, error) {
	if c.ServerNodeID == nil {
		return store.Node{}, store.ErrNotFound
	}
	return m.store.Node(ctx, *c.ServerNodeID)
}

func (m *Manager) runJob(job store.Job, fn func(context.Context, io.Writer) error, after func(context.Context, error)) {
	m.RunJob(job, installTimeout+readyTimeout, fn, after)
}

// RunJob runs fn for a job created in the store, in the calling goroutine.
// Its output streams into the job log; when fn returns, after runs and the
// job is finished with fn's error. timeout bounds the whole job.
func (m *Manager) RunJob(job store.Job, timeout time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	log := newJobLog(m.store, job.ID)
	err := fn(ctx, log)
	if err != nil {
		fmt.Fprintf(log, "==> Failed: %v\n", err)
	} else {
		fmt.Fprintf(log, "==> Done\n")
	}
	log.Close()

	// Record the outcome even if the job's own context ran out.
	bg, cancelBG := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelBG()
	after(bg, err)
	if ferr := m.store.FinishJob(bg, job.ID, err); ferr != nil {
		m.logger.Error("finish job", "job", job.ID, "err", ferr)
	}
	if err != nil {
		m.logger.Warn("job failed", "job", job.ID, "kind", job.Kind, "err", err)
	} else {
		m.logger.Info("job succeeded", "job", job.ID, "kind", job.Kind)
	}
}

func (m *Manager) installK3s(ctx context.Context, log io.Writer, nodeID int64, role string) error {
	node, err := m.store.Node(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.ClusterID == nil {
		return store.ErrNoCluster
	}
	cluster, err := m.store.Cluster(ctx, *node.ClusterID)
	if err != nil {
		return fmt.Errorf("load cluster: %w", err)
	}
	fmt.Fprintf(log, "==> Installing k3s %s for cluster %q\n", role, cluster.Name)

	var server store.Node
	if role == store.K3sAgent {
		if server, err = m.ServerNode(ctx, cluster); err != nil {
			return fmt.Errorf("load server node: %w", err)
		}
	}

	fmt.Fprintf(log, "==> Connecting to %s@%s:%d\n", node.Username, node.Host, node.Port)
	client, _, err := m.connect(ctx, node)
	if err != nil {
		return err
	}
	defer client.Close()

	script := k3sInstallScript(node, role, cluster.Token, server.Host, cluster.Tailscale)
	if err := m.runScript(ctx, client, node, script, log); err != nil {
		return err
	}

	var version bytes.Buffer
	if err := exec(ctx, client, "k3s --version", "", commandTimeout, &version, nil); err != nil {
		return fmt.Errorf("read k3s version: %w", err)
	}
	ver := parseK3sVersion(version.String())
	fmt.Fprintf(log, "==> k3s %s installed\n", ver)

	if role == store.K3sServer {
		// Read the admin kubeconfig without echoing it into the job log.
		var kc bytes.Buffer
		if err := m.rootExec(ctx, client, node, "cat /etc/rancher/k3s/k3s.yaml\n", commandTimeout, &kc, nil); err != nil {
			return fmt.Errorf("read kubeconfig: %w", err)
		}
		external := "https://" + net.JoinHostPort(node.Host, k3sAPIPort)
		config := strings.Replace(kc.String(), "https://127.0.0.1:"+k3sAPIPort, external, 1)
		// k3s names the cluster, user, and context "default"; use the
		// cluster's name so several kubeconfigs can be merged.
		config = strings.ReplaceAll(config, ": default\n", ": "+cluster.Name+"\n")
		if err := m.store.SetClusterKubeconfig(ctx, cluster.ID, config); err != nil {
			return err
		}
		fmt.Fprintf(log, "==> Saved kubeconfig (API server %s)\n", external)
	} else {
		if err := m.waitForK8sNode(ctx, log, server, node.Name); err != nil {
			return err
		}
	}

	return m.store.SetNodeK3s(ctx, nodeID, role, store.K3sInstalled, ver)
}

// waitForK8sNode polls the server until the named node reports Ready.
func (m *Manager) waitForK8sNode(ctx context.Context, log io.Writer, server store.Node, name string) error {
	fmt.Fprintf(log, "==> Waiting for %s to become Ready in the cluster\n", name)
	deadline := time.Now().Add(readyTimeout)
	for {
		nodes, err := m.ClusterNodes(ctx, server)
		if err == nil {
			for _, n := range nodes {
				if n.Name == name && n.Ready {
					fmt.Fprintf(log, "==> %s is Ready\n", name)
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("node did not become Ready: %w", err)
			}
			return errors.New("node did not become Ready in time")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func (m *Manager) uninstallK3s(ctx context.Context, log io.Writer, nodeID int64) error {
	node, err := m.store.Node(ctx, nodeID)
	if err != nil {
		return err
	}

	fmt.Fprintf(log, "==> Connecting to %s@%s:%d\n", node.Username, node.Host, node.Port)
	client, _, err := m.connect(ctx, node)
	if err != nil {
		return err
	}
	defer client.Close()

	if err := m.runScript(ctx, client, node, k3sUninstallScript, log); err != nil {
		return err
	}

	if node.K3sRole == store.K3sAgent && node.ClusterID != nil {
		if cluster, err := m.store.Cluster(ctx, *node.ClusterID); err == nil {
			if server, err := m.ServerNode(ctx, cluster); err == nil {
				fmt.Fprintf(log, "==> Removing %s from the cluster\n", node.Name)
				if err := m.deleteK8sNode(ctx, server, node.Name); err != nil {
					fmt.Fprintf(log, "warning: could not remove the node object: %v\n", err)
				}
			}
		}
	}
	return m.store.FinishK3sUninstall(ctx, nodeID)
}

// K8sNode is a Kubernetes node as reported by the k3s server.
type K8sNode struct {
	Name           string   `json:"name"`
	Ready          bool     `json:"ready"`
	Roles          []string `json:"roles"`
	KubeletVersion string   `json:"kubelet_version"`
	InternalIP     string   `json:"internal_ip"`
}

// ClusterNodes asks the k3s server for its nodes.
func (m *Manager) ClusterNodes(ctx context.Context, server store.Node) ([]K8sNode, error) {
	client, _, err := m.connect(ctx, server)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	var out bytes.Buffer
	if err := m.rootExec(ctx, client, server, "k3s kubectl get nodes -o json\n", commandTimeout, &out, nil); err != nil {
		return nil, sudoHint(err)
	}
	return parseK8sNodes(out.Bytes())
}

func (m *Manager) deleteK8sNode(ctx context.Context, server store.Node, name string) error {
	client, _, err := m.connect(ctx, server)
	if err != nil {
		return err
	}
	defer client.Close()
	return m.rootExec(ctx, client, server, "k3s kubectl delete node --ignore-not-found "+shellQuote(name)+"\n",
		commandTimeout, io.Discard, nil)
}

func parseK8sNodes(data []byte) ([]K8sNode, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
				Addresses []struct {
					Type    string `json:"type"`
					Address string `json:"address"`
				} `json:"addresses"`
				NodeInfo struct {
					KubeletVersion string `json:"kubeletVersion"`
				} `json:"nodeInfo"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parse kubectl output: %w", err)
	}
	out := make([]K8sNode, 0, len(list.Items))
	for _, it := range list.Items {
		n := K8sNode{Name: it.Metadata.Name, KubeletVersion: it.Status.NodeInfo.KubeletVersion, Roles: []string{}}
		for _, c := range it.Status.Conditions {
			if c.Type == "Ready" {
				n.Ready = c.Status == "True"
			}
		}
		for _, a := range it.Status.Addresses {
			if a.Type == "InternalIP" {
				n.InternalIP = a.Address
			}
		}
		for label := range it.Metadata.Labels {
			if role, ok := strings.CutPrefix(label, "node-role.kubernetes.io/"); ok {
				n.Roles = append(n.Roles, role)
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// parseK3sVersion extracts "v1.31.4+k3s1" from `k3s --version` output.
func parseK3sVersion(out string) string {
	fields := strings.Fields(out)
	for i, f := range fields {
		if f == "version" && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return strings.TrimSpace(out)
}

// runScript runs a root script whose stderr is merged into stdout (see
// `exec 2>&1` in the scripts) so the log keeps its order. On failure the
// last output line, which the scripts make the error message, is returned.
func (m *Manager) runScript(ctx context.Context, client *ssh.Client, node store.Node, script string, log io.Writer) error {
	tail := &lastLineWriter{}
	err := m.rootExec(ctx, client, node, script, installTimeout, io.MultiWriter(log, tail), log)
	if err == nil {
		return nil
	}
	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) && tail.last() != "" {
		err = errors.New(tail.last())
	}
	return sudoHint(err)
}

// lastLineWriter remembers the last non-empty line written to it.
type lastLineWriter struct {
	mu  sync.Mutex
	buf []byte
}

func (w *lastLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	if len(w.buf) > 4096 {
		w.buf = w.buf[len(w.buf)-4096:]
	}
	return len(p), nil
}

func (w *lastLineWriter) last() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.TrimPrefix(lastLine(string(w.buf)), "error: ")
}

func sudoHint(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "a password is required") || strings.Contains(msg, "a terminal is required"):
		return fmt.Errorf("the SSH user needs passwordless sudo, root, or password login: %w", err)
	case strings.Contains(msg, "incorrect password attempt"):
		return fmt.Errorf("sudo rejected the stored password: %w", err)
	case strings.Contains(msg, "is not in the sudoers file") || strings.Contains(msg, "not allowed to run sudo"):
		return fmt.Errorf("the SSH user is not allowed to use sudo: %w", err)
	}
	return err
}

func k3sInstallScript(node store.Node, role, token, serverHost string, tailscale bool) string {
	extra := ""
	if tailscale {
		extra = tailnetFlags(node)
	}
	var b strings.Builder
	b.WriteString(k3sPreflight)
	if role == store.K3sServer {
		b.WriteString(`
log "Configuring firewall (if ufw is active)"
open_ports 6443/tcp 10250/tcp 8472/udp 2379:2380/tcp
log "Installing k3s server"
`)
		fmt.Fprintf(&b, "curl -sfL https://get.k3s.io | K3S_TOKEN=%s INSTALL_K3S_CHANNEL=stable sh -s - server --cluster-init --node-name %s --tls-san %s --write-kubeconfig-mode 0600%s\n",
			shellQuote(token), shellQuote(node.Name), shellQuote(node.Host), extra)
		fmt.Fprintf(&b, `
log "Waiting for the node to become Ready"
i=0
until k3s kubectl get node %[1]s --no-headers 2>/dev/null | grep -qw Ready; do
  i=$((i+1)); [ "$i" -ge 60 ] && { echo "error: node did not become Ready" >&2; exit 1; }
  sleep 3
done
k3s kubectl get node %[1]s --no-headers
`, shellQuote(node.Name))
	} else {
		b.WriteString(`
log "Configuring firewall (if ufw is active)"
open_ports 10250/tcp 8472/udp
`)
		url := "https://" + net.JoinHostPort(serverHost, k3sAPIPort)
		fmt.Fprintf(&b, "log %s\n", shellQuote("Checking that the server "+url+" is reachable"))
		fmt.Fprintf(&b, "curl -sk --max-time 10 -o /dev/null %s || { echo %s >&2; exit 1; }\n",
			shellQuote(url+"/ping"), shellQuote("error: cannot reach the k3s server at "+url+" from this node"))
		b.WriteString("log \"Installing k3s agent\"\n")
		fmt.Fprintf(&b, "curl -sfL https://get.k3s.io | K3S_URL=%s K3S_TOKEN=%s INSTALL_K3S_CHANNEL=stable sh -s - agent --node-name %s%s\n",
			shellQuote(url), shellQuote(token), shellQuote(node.Name), extra)
	}
	return b.String()
}

const k3sPreflight = `set -eu
exec 2>&1
export DEBIAN_FRONTEND=noninteractive
log() { echo "==> $*"; }

log "Checking the operating system"
. /etc/os-release
if [ "${ID:-}" != "ubuntu" ]; then
  echo "error: minikloud installs k3s on Ubuntu only (this node runs ${PRETTY_NAME:-unknown})" >&2
  exit 1
fi
case "$(uname -m)" in
  x86_64|aarch64) ;;
  *) echo "error: unsupported architecture $(uname -m); need x86_64 or aarch64" >&2; exit 1 ;;
esac
if [ ! -d /run/systemd/system ]; then
  echo "error: systemd is not running on this node; k3s needs it" >&2
  exit 1
fi
echo "$PRETTY_NAME on $(uname -m)"

free_mb=$(df -Pm /var/lib 2>/dev/null | awk 'NR==2{print $4}')
if [ -n "${free_mb:-}" ] && [ "$free_mb" -lt 20480 ]; then
  echo "Warning: only $((free_mb / 1024)) GB is free under /var/lib. k3s and the platform need about 20 GB;" \
    "with less, the kubelet evicts pods when the disk fills."
fi

if ! command -v curl >/dev/null 2>&1; then
  log "Installing curl"
  apt-get update -q
  apt-get install -y -q curl ca-certificates
fi

open_ports() {
  if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
    for p in "$@"; do ufw allow "$p"; done
    ufw allow from 10.42.0.0/16 to any
    ufw allow from 10.43.0.0/16 to any
  else
    echo "ufw is not active; nothing to do"
  fi
}
`

const k3sUninstallScript = `set -eu
exec 2>&1
log() { echo "==> $*"; }
if [ -x /usr/local/bin/k3s-agent-uninstall.sh ]; then
  log "Uninstalling k3s agent"
  /usr/local/bin/k3s-agent-uninstall.sh
elif [ -x /usr/local/bin/k3s-uninstall.sh ]; then
  log "Uninstalling k3s server"
  /usr/local/bin/k3s-uninstall.sh
else
  log "k3s is not installed on this node; nothing to remove"
fi
`

// jobLog streams job output into the database, flushing at most every
// 500ms so the UI can follow along without a write per byte.
type jobLog struct {
	st   *store.Store
	id   int64
	mu   sync.Mutex
	buf  bytes.Buffer
	stop chan struct{}
	done chan struct{}
}

func newJobLog(st *store.Store, id int64) *jobLog {
	l := &jobLog{st: st, id: id, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(l.done)
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				l.flush()
			case <-l.stop:
				l.flush()
				return
			}
		}
	}()
	return l
}

func (l *jobLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *jobLog) flush() {
	l.mu.Lock()
	text := l.buf.String()
	l.buf.Reset()
	l.mu.Unlock()
	if text == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = l.st.AppendJobLog(ctx, l.id, text)
}

func (l *jobLog) Close() {
	close(l.stop)
	<-l.done
}

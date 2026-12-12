package nodes

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
	"minikloud/internal/tsdb"
)

const (
	dialTimeout    = 10 * time.Second
	commandTimeout = 20 * time.Second
)

var ErrHostKeyMismatch = errors.New("host key changed since first contact; if the machine was rebuilt, reset its host key")

// Manager connects to nodes over SSH using minikloud's own key.
type Manager struct {
	tunnels tunnels
	store   *store.Store
	signer  ssh.Signer
	box     *secrets.Box
	logger  *slog.Logger

	// last is the previous reading of each node, which a rate needs.
	mu      sync.Mutex
	last    map[int64]usage
	metrics tsdb.Sink
}

// SetMetrics says where to keep what each check measures.
func (m *Manager) SetMetrics(s tsdb.Sink) { m.metrics = s }

func NewManager(st *store.Store, signer ssh.Signer, box *secrets.Box, logger *slog.Logger) *Manager {
	return &Manager{store: st, signer: signer, box: box, logger: logger, last: map[int64]usage{}}
}

// PublicKey is the authorized_keys line to install on every node.
func (m *Manager) PublicKey() string { return AuthorizedKey(m.signer) }

// Fingerprint is the SHA256 fingerprint of minikloud's public key.
func (m *Manager) Fingerprint() string { return ssh.FingerprintSHA256(m.signer.PublicKey()) }

// Check connects to the node, refreshes its facts, and records the result.
func (m *Manager) Check(ctx context.Context, id int64) (store.Node, error) {
	node, err := m.store.Node(ctx, id)
	if err != nil {
		return store.Node{}, err
	}

	result := store.NodeCheck{CheckedAt: time.Now()}
	facts, use, hostKey, err := m.probe(ctx, node)
	if err != nil {
		result.Status = store.NodeOffline
		result.LastError = err.Error()
	} else {
		result.Status = store.NodeOnline
		result.Facts = &facts
		result.HostKey = hostKey
		m.record(ctx, node.ID, facts, use)
	}
	if err := m.store.RecordNodeCheck(ctx, id, result); err != nil {
		return store.Node{}, err
	}
	return m.store.Node(ctx, id)
}

// CheckAll checks every node, a few at a time.
func (m *Manager) CheckAll(ctx context.Context) {
	nodes, err := m.store.ListNodes(ctx)
	if err != nil {
		m.logger.Error("list nodes", "err", err)
		return
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, n := range nodes {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := m.Check(ctx, n.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				m.logger.Error("check node", "node", n.Name, "err", err)
			}
		}()
	}
	wg.Wait()
}

// Run checks all nodes every interval until ctx is cancelled.
func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.CheckAll(ctx)
		}
	}
}

// InstallKey logs in with a password once and appends minikloud's public key
// to the user's authorized_keys. The password is not stored.
func (m *Manager) InstallKey(ctx context.Context, id int64, password string) error {
	node, err := m.store.Node(ctx, id)
	if err != nil {
		return err
	}
	client, _, err := m.dial(ctx, node, passwordAuth(password)...)
	if errors.Is(err, errAuth) {
		return errors.New("authentication failed: wrong password, or the node does not allow password login")
	}
	if err != nil {
		return err
	}
	defer client.Close()

	// Idempotent: only append when the exact key is not already present.
	script := fmt.Sprintf(`set -e
umask 077
mkdir -p "$HOME/.ssh"
touch "$HOME/.ssh/authorized_keys"
grep -qxF %[1]s "$HOME/.ssh/authorized_keys" || echo %[1]s >> "$HOME/.ssh/authorized_keys"
`, shellQuote(m.PublicKey()))
	_, err = run(ctx, client, script)
	return err
}

func (m *Manager) probe(ctx context.Context, node store.Node) (store.NodeFacts, usage, string, error) {
	client, hostKey, err := m.connect(ctx, node)
	if err != nil {
		return store.NodeFacts{}, usage{}, "", err
	}
	defer client.Close()

	out, err := run(ctx, client, factsScript)
	if err != nil {
		return store.NodeFacts{}, usage{}, "", err
	}
	return parseFacts(out), parseUsage(out), hostKey, nil
}

// dial opens an SSH connection, enforcing trust-on-first-use for the host
// key. It returns the host key the server presented (authorized_keys format).
func (m *Manager) dial(ctx context.Context, node store.Node, auth ...ssh.AuthMethod) (*ssh.Client, string, error) {
	var known ssh.PublicKey
	if node.HostKey != "" {
		k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(node.HostKey))
		if err != nil {
			return nil, "", fmt.Errorf("stored host key is invalid: %w", err)
		}
		known = k
	}

	var presented string
	cfg := &ssh.ClientConfig{
		User: node.Username,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if known != nil && !bytes.Equal(key.Marshal(), known.Marshal()) {
				return ErrHostKeyMismatch
			}
			presented = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
			return nil
		},
		Timeout: dialTimeout,
	}

	addr := net.JoinHostPort(node.Host, strconv.Itoa(node.Port))
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return nil, "", err
	}
	// Bound the handshake too; cleared once the connection is up.
	_ = conn.SetDeadline(time.Now().Add(dialTimeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		if errors.Is(err, ErrHostKeyMismatch) {
			return nil, "", ErrHostKeyMismatch
		}
		return nil, "", simplifyAuthError(err)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), presented, nil
}

// run executes script with `sh -s` (independent of the login shell) and
// returns stdout.
func run(ctx context.Context, client *ssh.Client, script string) (string, error) {
	var stdout bytes.Buffer
	err := exec(ctx, client, "sh -s", script, commandTimeout, &stdout, nil)
	return stdout.String(), err
}

// exec runs cmd with script on stdin. stdout and stderr stream to the given
// writers (stderr may be nil: it is then captured for the error message).
func exec(ctx context.Context, client *ssh.Client, cmd, script string, timeout time.Duration, stdout, stderr io.Writer) error {
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()

	var errBuf bytes.Buffer
	sess.Stdin = strings.NewReader(script)
	sess.Stdout = stdout
	if stderr != nil {
		sess.Stderr = io.MultiWriter(stderr, &errBuf)
	} else {
		sess.Stderr = &errBuf
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		if err != nil {
			msg := lastLine(errBuf.String())
			var exitErr *ssh.ExitError
			switch {
			case msg != "" && errors.As(err, &exitErr):
				return errors.New(msg) // the command's own message says it best
			case msg != "":
				return fmt.Errorf("%w: %s", err, msg)
			}
			return err
		}
		return nil
	case <-ctx.Done():
		// Closing the session ends the command. The connection may be shared.
		return fmt.Errorf("command timed out: %w", ctx.Err())
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

var errAuth = errors.New("authentication failed: install the minikloud public key in ~/.ssh/authorized_keys on the node")

func simplifyAuthError(err error) error {
	if strings.Contains(err.Error(), "unable to authenticate") {
		return errAuth
	}
	return err
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const factsScript = `
echo "hostname=$(hostname 2>/dev/null)"
echo "os=$( (. /etc/os-release 2>/dev/null && echo "$PRETTY_NAME") || (sw_vers -productName 2>/dev/null && sw_vers -productVersion 2>/dev/null) | tr '\n' ' ' )"
echo "kernel=$(uname -r)"
echo "arch=$(uname -m)"
echo "cpus=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null)"
echo "memory_mb=$(awk '/^MemTotal:/{print int($2/1024)}' /proc/meminfo 2>/dev/null)"
echo "uptime_s=$(cut -d. -f1 /proc/uptime 2>/dev/null)"
echo "cpu_jiffies=$(awk '/^cpu /{t=0; for(i=2;i<=NF;i++) t+=$i; print t-$5-$6, t}' /proc/stat 2>/dev/null)"
echo "mem_avail_kb=$(awk '/^MemAvailable:/{print $2}' /proc/meminfo 2>/dev/null)"
echo "net_bytes=$(awk -F'[: ]+' 'NR>2 && $2 !~ /^(lo|flannel|cni|veth|docker|cali|br-)/ {rx+=$3; tx+=$11} END{print rx+0, tx+0}' /proc/net/dev 2>/dev/null)"
echo "load1=$(cut -d' ' -f1 /proc/loadavg 2>/dev/null)"
disk=$( (df -Pm /var/lib 2>/dev/null || df -Pm / 2>/dev/null) | awk 'NR==2{print $2, $4}')
echo "disk_total_mb=${disk%% *}"
echo "disk_free_mb=${disk##* }"
`

func parseFacts(out string) store.NodeFacts {
	var f store.NodeFacts
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "hostname":
			f.Hostname = v
		case "os":
			f.OS = v
		case "kernel":
			f.Kernel = v
		case "arch":
			f.Arch = v
		case "cpus":
			f.CPUs, _ = strconv.Atoi(v)
		case "memory_mb":
			f.MemoryMB, _ = strconv.Atoi(v)
		case "uptime_s":
			f.UptimeS, _ = strconv.ParseInt(v, 10, 64)
		case "disk_total_mb":
			f.DiskTotalMB, _ = strconv.Atoi(v)
		case "disk_free_mb":
			f.DiskFreeMB, _ = strconv.Atoi(v)
		}
	}
	return f
}

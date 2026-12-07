package nodes

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

// fakeSSHServer accepts a password, plus any public key that was "installed"
// through the authorized_keys script. It answers `sh -s` with canned output.
type fakeSSHServer struct {
	addr     string
	password string

	mu        sync.Mutex
	installed map[string]bool // marshalled public keys
	hostKey   ssh.Signer

	// k3s simulation
	failInstall   bool
	k8sNodes      map[string]bool // node names that joined
	commands      []string
	sudoPasswords []string // passwords received by the sudo askpass wrapper
}

// trust makes the server accept key for public-key login.
func (f *fakeSSHServer) trust(key ssh.PublicKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed[string(key.Marshal())] = true
}

func newHostKey(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func startFakeSSH(t *testing.T, password string) *fakeSSHServer {
	t.Helper()
	srv := &fakeSSHServer{password: password, installed: map[string]bool{}, hostKey: newHostKey(t), k8sNodes: map[string]bool{}}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv.addr = ln.Addr().String()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handle(conn)
		}
	}()
	return srv
}

func (f *fakeSSHServer) config() *ssh.ServerConfig {
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if f.password != "" && string(pw) == f.password {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.installed[string(key.Marshal())] {
				return nil, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	f.mu.Lock()
	cfg.AddHostKey(f.hostKey)
	f.mu.Unlock()
	return cfg
}

func (f *fakeSSHServer) handle(conn net.Conn) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, f.config())
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, requests, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			defer ch.Close()
			for req := range requests {
				if req.Type != "exec" {
					req.Reply(false, nil)
					continue
				}
				req.Reply(true, nil)
				var payload struct{ Command string }
				ssh.Unmarshal(req.Payload, &payload)
				script, _ := io.ReadAll(ch)
				code := f.exec(payload.Command, string(script), ch, ch.Stderr())
				status := make([]byte, 4)
				binary.BigEndian.PutUint32(status, code)
				ch.SendRequest("exit-status", false, status)
				return
			}
		}()
	}
}

const fakeKubeconfig = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: Q0EK
    server: https://127.0.0.1:6443
  name: default
contexts:
- context:
    cluster: default
    user: default
  name: default
current-context: default
kind: Config
users:
- name: default
  user:
    client-certificate-data: Q0VSVAo=
    client-key-data: U0VDUkVUS0VZCg==
`

var nodeNameArg = regexp.MustCompile(`--node-name '([^']+)'`)

func (f *fakeSSHServer) exec(cmd, script string, out, errOut io.Writer) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, cmd)

	if strings.Contains(cmd, "MK_SUDO_PW") {
		// sudo askpass wrapper: first stdin line is the sudo password.
		pw, rest, _ := strings.Cut(script, "\n")
		f.sudoPasswords = append(f.sudoPasswords, pw)
		script = rest
	}
	all := cmd + "\n" + script

	switch {
	case strings.Contains(script, "authorized_keys"):
		// The key is the single-quoted argument to grep.
		start := strings.Index(script, "'")
		end := strings.Index(script[start+1:], "'")
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(script[start+1 : start+1+end]))
		if err == nil {
			f.installed[string(key.Marshal())] = true
		}
	case strings.Contains(script, "get.k3s.io"):
		io.WriteString(out, "==> Checking the operating system\nUbuntu 24.04 LTS on x86_64\n==> Installing k3s\n")
		if f.failInstall {
			io.WriteString(out, "error: download failed\n")
			return 1
		}
		if m := nodeNameArg.FindStringSubmatch(script); m != nil {
			f.k8sNodes[m[1]] = true
		}
	case strings.Contains(script, "k3s-uninstall.sh"):
		io.WriteString(out, "==> Uninstalling k3s\n")
	case strings.Contains(all, "k3s --version"):
		io.WriteString(out, "k3s version v1.31.4+k3s1 (a562d090)\ngo version go1.22.9\n")
	case strings.Contains(all, "k3s.yaml"):
		io.WriteString(out, fakeKubeconfig)
	case strings.Contains(all, "kubectl get nodes -o json"):
		var items []string
		for name := range f.k8sNodes {
			items = append(items, fmt.Sprintf(`{"metadata":{"name":%q,"labels":{"node-role.kubernetes.io/control-plane":"true"}},"status":{"conditions":[{"type":"Ready","status":"True"}],"nodeInfo":{"kubeletVersion":"v1.31.4+k3s1"}}}`, name))
		}
		fmt.Fprintf(out, `{"items":[%s]}`, strings.Join(items, ","))
	case strings.Contains(all, "kubectl delete node"):
		for name := range f.k8sNodes {
			if strings.Contains(all, "'"+name+"'") {
				delete(f.k8sNodes, name)
			}
		}
	default:
		io.WriteString(out, "hostname=web-1\nos=Ubuntu 24.04 LTS\nkernel=6.8.0\narch=x86_64\ncpus=4\nmemory_mb=7951\nuptime_s=3600\ndisk_total_mb=19000\ndisk_free_mb=9000\n")
	}
	return 0
}

func (f *fakeSSHServer) rotateHostKey(t *testing.T) {
	f.mu.Lock()
	f.hostKey = newHostKey(t)
	f.mu.Unlock()
}

func setup(t *testing.T, fake *fakeSSHServer) (*Manager, *store.Store, store.Node) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	signer, err := LoadOrCreateKey(filepath.Join(t.TempDir(), "ssh", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, signer, box, slog.New(slog.NewTextHandler(io.Discard, nil)))

	host, portStr, _ := net.SplitHostPort(fake.addr)
	port, _ := strconv.Atoi(portStr)
	node, err := st.CreateNode(context.Background(), store.Node{Name: "web-1", Host: host, Port: port, Username: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	return m, st, node
}

func TestCheckWithoutKeyInstalledIsOffline(t *testing.T) {
	fake := startFakeSSH(t, "")
	m, _, node := setup(t, fake)

	got, err := m.Check(context.Background(), node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.NodeOffline || !strings.Contains(got.LastError, "authorized_keys") {
		t.Fatalf("status=%s err=%q", got.Status, got.LastError)
	}
	if got.HostKey != "" {
		t.Fatal("host key must not be saved when the check failed")
	}
}

func TestInstallKeyThenCheck(t *testing.T) {
	fake := startFakeSSH(t, "hunter2")
	m, _, node := setup(t, fake)
	ctx := context.Background()

	if err := m.InstallKey(ctx, node.ID, "wrong"); err == nil || !strings.Contains(err.Error(), "wrong password") {
		t.Fatalf("install with wrong password: %v", err)
	}
	if err := m.InstallKey(ctx, node.ID, "hunter2"); err != nil {
		t.Fatal(err)
	}

	got, err := m.Check(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.NodeOnline {
		t.Fatalf("status=%s err=%q", got.Status, got.LastError)
	}
	want := store.NodeFacts{Hostname: "web-1", OS: "Ubuntu 24.04 LTS", Kernel: "6.8.0", Arch: "x86_64", CPUs: 4, MemoryMB: 7951, UptimeS: 3600, DiskTotalMB: 19000, DiskFreeMB: 9000}
	if got.Facts != want {
		t.Fatalf("facts = %+v", got.Facts)
	}
	if got.HostKey == "" || got.LastCheckedAt == nil {
		t.Fatal("host key or check time not recorded")
	}
}

func TestHostKeyChangeIsRejectedUntilReset(t *testing.T) {
	fake := startFakeSSH(t, "pw")
	m, st, node := setup(t, fake)
	ctx := context.Background()
	if err := m.InstallKey(ctx, node.ID, "pw"); err != nil {
		t.Fatal(err)
	}
	first, _ := m.Check(ctx, node.ID)

	fake.rotateHostKey(t)
	got, err := m.Check(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.NodeOffline || !strings.Contains(got.LastError, "host key changed") {
		t.Fatalf("status=%s err=%q", got.Status, got.LastError)
	}
	if got.HostKey != first.HostKey {
		t.Fatal("stored host key was overwritten by an untrusted key")
	}
	// Facts from the last good check are kept.
	if got.Facts.Hostname != "web-1" {
		t.Fatalf("facts lost: %+v", got.Facts)
	}

	if err := st.ResetNodeHostKey(ctx, node.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = m.Check(ctx, node.ID)
	if got.Status != store.NodeOnline || got.HostKey == first.HostKey {
		t.Fatalf("after reset: status=%s", got.Status)
	}
}

func TestLoadOrCreateKeyIsStable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh", "id_ed25519")
	a, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.PublicKey().Marshal(), b.PublicKey().Marshal()) {
		t.Fatal("key changed between loads")
	}
	if !strings.HasPrefix(AuthorizedKey(a), "ssh-ed25519 ") {
		t.Fatalf("authorized key = %q", AuthorizedKey(a))
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote(`a'b`); got != `'a'\''b'` {
		t.Fatalf("got %s", got)
	}
}

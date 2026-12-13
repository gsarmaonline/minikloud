package nodes

import (
	"context"
	"errors"
	"net"
	osexec "os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"minikloud/internal/store"
)

// addNode creates a node on the fake server with minikloud's key installed.
func addNode(t *testing.T, m *Manager, st *store.Store, fake *fakeSSHServer, name, host, user string) store.Node {
	t.Helper()
	_, port := splitAddr(t, fake.addr)
	n, err := st.CreateNode(context.Background(), store.Node{Name: name, Host: host, Port: port, Username: user})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.InstallKey(context.Background(), n.ID, fake.password); err != nil {
		t.Fatal(err)
	}
	return n
}

func newCluster(t *testing.T, st *store.Store, name string) store.Cluster {
	t.Helper()
	token, err := NewClusterToken()
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateCluster(context.Background(), name, token)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func waitJob(t *testing.T, st *store.Store, id int64) store.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		j, err := st.Job(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != store.JobRunning {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %d did not finish", id)
	return store.Job{}
}

func node(t *testing.T, st *store.Store, id int64) store.Node {
	t.Helper()
	n, err := st.Node(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestK3sClusterLifecycle(t *testing.T) {
	fake := startFakeSSH(t, "pw")
	m, st, _ := setup(t, fake) // setup's node is unused here
	ctx := context.Background()

	server := addNode(t, m, st, fake, "cp-1", "localhost", "ubuntu")
	agent := addNode(t, m, st, fake, "worker-1", "127.0.0.1", "root")

	// A node outside any cluster cannot get k3s.
	if _, err := m.StartK3sInstall(ctx, server.ID); !errors.Is(err, store.ErrNoCluster) {
		t.Fatalf("install without cluster: %v", err)
	}

	prod := newCluster(t, st, "prod")
	for _, n := range []store.Node{server, agent} {
		if err := st.SetNodeCluster(ctx, n.ID, &prod.ID); err != nil {
			t.Fatal(err)
		}
	}

	// First node becomes the server.
	job, err := m.StartK3sInstall(ctx, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("server install: %s %s\n%s", j.Status, j.Error, j.Log)
	} else {
		if strings.Contains(j.Log, prod.Token) || strings.Contains(j.Log, "client-key-data") {
			t.Fatalf("job log leaks a secret:\n%s", j.Log)
		}
	}
	got := node(t, st, server.ID)
	if got.K3sRole != store.K3sServer || got.K3sStatus != store.K3sInstalled || got.K3sVersion != "v1.31.4+k3s1" {
		t.Fatalf("server node: %+v", got)
	}
	c, _ := st.Cluster(ctx, prod.ID)
	if !strings.Contains(c.Kubeconfig, "server: https://localhost:6443") ||
		!strings.Contains(c.Kubeconfig, "current-context: prod") {
		t.Fatalf("kubeconfig not rewritten:\n%s", c.Kubeconfig)
	}
	// Non-root users go through sudo.
	if !containsCommand(fake, "sudo -n sh -s") {
		t.Fatalf("no sudo used for non-root user: %v", fake.commands)
	}

	// Second node joins as an agent and waits for Ready.
	job, err = m.StartK3sInstall(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded || !strings.Contains(j.Log, "worker-1 is Ready") {
		t.Fatalf("agent install: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	if got := node(t, st, agent.ID); got.K3sRole != store.K3sAgent || got.K3sStatus != store.K3sInstalled {
		t.Fatalf("agent node: %+v", got)
	}

	// Nodes with k3s cannot move, be deleted, or have their cluster deleted.
	var pre *store.Precondition
	if err := st.SetNodeCluster(ctx, agent.ID, nil); !errors.As(err, &pre) {
		t.Fatalf("move installed node: %v", err)
	}
	if err := st.DeleteNode(ctx, agent.ID); !errors.Is(err, store.ErrK3sPresent) {
		t.Fatalf("delete installed node: %v", err)
	}
	if err := st.DeleteCluster(ctx, prod.ID); !errors.Is(err, store.ErrClusterInUse) {
		t.Fatalf("delete cluster in use: %v", err)
	}
	// The server cannot go before its agents.
	if _, err := m.StartK3sUninstall(ctx, server.ID); !errors.As(err, &pre) {
		t.Fatalf("uninstall server with agents: %v", err)
	}

	// Uninstall agent, then server.
	job, _ = m.StartK3sUninstall(ctx, agent.ID)
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("agent uninstall: %s %s", j.Status, j.Error)
	}
	if fake.k8sNodes["worker-1"] {
		t.Fatal("agent's node object was not deleted from the cluster")
	}
	job, _ = m.StartK3sUninstall(ctx, server.ID)
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("server uninstall: %s %s", j.Status, j.Error)
	}
	c, _ = st.Cluster(ctx, prod.ID)
	if c.ServerNodeID != nil || c.Kubeconfig != "" {
		t.Fatalf("cluster still has a server: %+v", c)
	}
	if got := node(t, st, server.ID); got.K3sStatus != store.K3sNone || got.K3sRole != "" {
		t.Fatalf("server node after uninstall: %+v", got)
	}
	if err := st.DeleteCluster(ctx, prod.ID); err != nil {
		t.Fatalf("delete empty cluster: %v", err)
	}
	if got := node(t, st, agent.ID); got.ClusterID != nil {
		t.Fatal("node still points at the deleted cluster")
	}
}

func TestK3sClustersAreIndependent(t *testing.T) {
	fake := startFakeSSH(t, "pw")
	m, st, _ := setup(t, fake)
	ctx := context.Background()

	a := addNode(t, m, st, fake, "a-1", "127.0.0.1", "root")
	b := addNode(t, m, st, fake, "b-1", "127.0.0.1", "root")
	ca, cb := newCluster(t, st, "alpha"), newCluster(t, st, "beta")
	st.SetNodeCluster(ctx, a.ID, &ca.ID)
	st.SetNodeCluster(ctx, b.ID, &cb.ID)

	for _, n := range []store.Node{a, b} {
		job, err := m.StartK3sInstall(ctx, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		waitJob(t, st, job.ID)
		if got := node(t, st, n.ID); got.K3sRole != store.K3sServer {
			t.Fatalf("%s: role %q, want server", n.Name, got.K3sRole)
		}
	}
}

func TestK3sAgentWaitsForServer(t *testing.T) {
	fake := startFakeSSH(t, "pw")
	m, st, _ := setup(t, fake)
	ctx := context.Background()

	fake.failInstall = true
	s1 := addNode(t, m, st, fake, "s-1", "127.0.0.1", "root")
	a1 := addNode(t, m, st, fake, "a-1", "127.0.0.1", "root")
	c := newCluster(t, st, "c")
	st.SetNodeCluster(ctx, s1.ID, &c.ID)
	st.SetNodeCluster(ctx, a1.ID, &c.ID)

	job, _ := m.StartK3sInstall(ctx, s1.ID)
	j := waitJob(t, st, job.ID)
	if j.Status != store.JobFailed || j.Error != "download failed" {
		t.Fatalf("failed install: %s %q", j.Status, j.Error)
	}
	if got := node(t, st, s1.ID); got.K3sStatus != store.K3sFailed {
		t.Fatalf("status %q, want failed", got.K3sStatus)
	}

	// The agent must wait for a working server.
	var pre *store.Precondition
	if _, err := m.StartK3sInstall(ctx, a1.ID); !errors.As(err, &pre) {
		t.Fatalf("agent before server: %v", err)
	}

	// Retrying the failed server keeps it the server, and works.
	fake.mu.Lock()
	fake.failInstall = false
	fake.mu.Unlock()
	job, _ = m.StartK3sInstall(ctx, s1.ID)
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("retry: %s %s", j.Status, j.Error)
	}
	if got := node(t, st, s1.ID); got.K3sRole != store.K3sServer {
		t.Fatalf("role after retry %q", got.K3sRole)
	}
}

func TestFailInterruptedJobs(t *testing.T) {
	fake := startFakeSSH(t, "pw")
	m, st, _ := setup(t, fake)
	ctx := context.Background()
	n := addNode(t, m, st, fake, "n-1", "127.0.0.1", "root")
	c := newCluster(t, st, "c")
	st.SetNodeCluster(ctx, n.ID, &c.ID)

	job, _, err := st.StartK3sInstall(ctx, n.ID) // job row only; nothing runs
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailInterruptedJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if j, _ := st.Job(ctx, job.ID); j.Status != store.JobFailed {
		t.Fatalf("job status %q", j.Status)
	}
	if got := node(t, st, n.ID); got.K3sStatus != store.K3sFailed {
		t.Fatalf("node status %q", got.K3sStatus)
	}
}

func TestParseK3sVersion(t *testing.T) {
	if v := parseK3sVersion("k3s version v1.31.4+k3s1 (a562d090)\ngo version go1.22.9\n"); v != "v1.31.4+k3s1" {
		t.Fatalf("got %q", v)
	}
}

func containsCommand(f *fakeSSHServer, cmd string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if c == cmd {
			return true
		}
	}
	return false
}

func splitAddr(t *testing.T, addr string) (string, int) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

// The install scripts are valid shell, and the disk warning in the preflight
// fires under 20 GB and not above it.
func TestInstallScriptDiskWarning(t *testing.T) {
	sh, err := osexec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	node := store.Node{Name: "n1", Host: "10.0.0.1"}
	for _, role := range []string{store.K3sServer, store.K3sAgent} {
		cmd := osexec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(k3sInstallScript(node, role, "token", "10.0.0.2", false))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s script: %v\n%s", role, err, out)
		}
	}

	start := strings.Index(k3sPreflight, "free_mb=")
	end := strings.Index(k3sPreflight[start:], "\nfi\n")
	if start < 0 || end < 0 {
		t.Fatal("no disk check in the preflight")
	}
	snippet := k3sPreflight[start : start+end+4]
	run := func(freeMB string) string {
		script := "df() { printf 'Filesystem 1M-blocks Used Available Capacity Mounted\\n/dev/x 90000 1 " + freeMB + " 90%% /\\n'; }\n" + snippet
		cmd := osexec.Command(sh, "-s")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("free %s: %v\n%s", freeMB, err, out)
		}
		return string(out)
	}
	if out := run("9216"); !strings.Contains(out, "only 9 GB is free") {
		t.Fatalf("no warning at 9 GB: %q", out)
	}
	if out := run("40960"); out != "" {
		t.Fatalf("warning at 40 GB: %q", out)
	}
}

func TestK3sScriptOnTailnet(t *testing.T) {
	node := store.Node{Name: "c-1", Host: "100.64.1.2"}
	server := k3sInstallScript(node, store.K3sServer, "tok", "", true)
	agent := k3sInstallScript(node, store.K3sAgent, "tok", "100.64.1.9", true)
	for name, s := range map[string]string{"server": server, "agent": agent} {
		if !strings.Contains(s, "--node-ip '100.64.1.2' --flannel-iface tailscale0") {
			t.Errorf("%s does not use the tailnet:\n%s", name, s)
		}
	}
	if !strings.Contains(agent, "https://100.64.1.9:6443") {
		t.Errorf("agent does not join through the server's tailnet address:\n%s", agent)
	}
	if plain := k3sInstallScript(node, store.K3sServer, "tok", "", false); strings.Contains(plain, "tailscale0") {
		t.Errorf("a cluster off the tailnet got its flags:\n%s", plain)
	}
}

func TestOnTailnet(t *testing.T) {
	for host, want := range map[string]bool{"100.64.0.1": true, "100.127.255.254": true, "100.128.0.1": false, "10.0.0.1": false, "49.12.1.1": false, "node.example": false} {
		if got := OnTailnet(host); got != want {
			t.Errorf("OnTailnet(%q) = %v", host, got)
		}
	}
}

func TestTailscaleScriptKeepsKeyOutOfLogs(t *testing.T) {
	s := tailscaleScript("c-1", "tskey-auth-abc'; rm -rf /")
	if !strings.Contains(s, `--auth-key='tskey-auth-abc'\''; rm -rf /'`) {
		t.Errorf("the key is not quoted:\n%s", s)
	}
	if strings.Contains(s, "set -x") {
		t.Error("the script would print the key")
	}
}

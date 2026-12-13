package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

// hetznerFake is just enough of the Hetzner Cloud API to check what is sent.
type hetznerFake struct {
	mu        sync.Mutex
	srv       *httptest.Server
	servers   map[int64]string // id -> status
	polls     int
	created   []map[string]any
	firewalls map[int64]map[string]any
	rules     map[int64]any
	deleted   []string
	nextID    int64
}

func newHetznerFake(t *testing.T) *hetznerFake {
	f := &hetznerFake{servers: map[int64]string{}, firewalls: map[int64]map[string]any{}, rules: map[int64]any{}, nextID: 100}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *hetznerFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer good-token" {
		w.WriteHeader(401)
		io.WriteString(w, `{"error":{"code":"unauthorized","message":"unable to authenticate"}}`)
		return
	}
	var body map[string]any
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&body)
	}
	p := r.URL.Path
	switch {
	case r.Method == "GET" && p == "/locations":
		io.WriteString(w, `{"locations":[{"name":"fsn1","description":"Falkenstein DC Park 1"}]}`)
	case r.Method == "GET" && p == "/server_types":
		io.WriteString(w, `{"server_types":[
		 {"name":"cx32","description":"CX32","cores":4,"memory":8,"disk":80,"architecture":"x86","deprecated":false,"prices":[{"price_monthly":{"gross":"7.5900"}}]},
		 {"name":"cx22","description":"CX22","cores":2,"memory":4,"disk":40,"architecture":"x86","deprecated":false,"prices":[{"price_monthly":{"gross":"4.5900"}}]},
		 {"name":"old","description":"old","cores":1,"memory":1,"disk":10,"architecture":"x86","deprecated":true,"prices":[]}]}`)
	case r.Method == "POST" && p == "/servers":
		f.created = append(f.created, body)
		f.nextID++
		f.servers[f.nextID] = "initializing"
		fmt.Fprintf(w, `{"server":{"id":%d,"status":"initializing","public_net":{"ipv4":{"ip":""}}}}`, f.nextID)
	case r.Method == "GET" && strings.HasPrefix(p, "/servers/"):
		var id int64
		fmt.Sscanf(p, "/servers/%d", &id)
		if _, ok := f.servers[id]; !ok {
			w.WriteHeader(404)
			io.WriteString(w, `{"error":{"code":"not_found","message":"server not found"}}`)
			return
		}
		f.polls++
		status, ip := "initializing", ""
		if f.polls%2 == 0 { // running on every second look
			status, ip = "running", fmt.Sprintf("203.0.113.%d", id-100)
		}
		fmt.Fprintf(w, `{"server":{"id":%d,"status":%q,"public_net":{"ipv4":{"ip":%q}}}}`, id, status, ip)
	case r.Method == "DELETE" && strings.HasPrefix(p, "/servers/"):
		var id int64
		fmt.Sscanf(p, "/servers/%d", &id)
		if _, ok := f.servers[id]; !ok {
			w.WriteHeader(404)
			io.WriteString(w, `{"error":{"code":"not_found","message":"server not found"}}`)
			return
		}
		delete(f.servers, id)
		f.deleted = append(f.deleted, fmt.Sprint(id))
		io.WriteString(w, `{}`)
	case r.Method == "GET" && p == "/firewalls":
		name := r.URL.Query().Get("name")
		out := []map[string]any{}
		for id, fw := range f.firewalls {
			if fw["name"] == name {
				out = append(out, map[string]any{"id": id})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"firewalls": out})
	case r.Method == "POST" && p == "/firewalls":
		f.nextID++
		f.firewalls[f.nextID] = body
		f.rules[f.nextID] = body["rules"]
		io.WriteString(w, `{"firewall":{"id":`+fmt.Sprint(f.nextID)+`}}`)
	case r.Method == "POST" && strings.HasSuffix(p, "/actions/set_rules"):
		var id int64
		fmt.Sscanf(p, "/firewalls/%d/", &id)
		f.rules[id] = body["rules"]
		io.WriteString(w, `{"actions":[]}`)
	case r.Method == "DELETE" && strings.HasPrefix(p, "/firewalls/"):
		var id int64
		fmt.Sscanf(p, "/firewalls/%d", &id)
		delete(f.firewalls, id)
		io.WriteString(w, `{}`)
	default:
		w.WriteHeader(404)
		fmt.Fprintf(w, `{"error":{"code":"not_found","message":"no route %s %s"}}`, r.Method, p)
	}
}

func TestHetznerClient(t *testing.T) {
	ctx := context.Background()
	f := newHetznerFake(t)

	bad := NewHetzner("wrong", f.srv.URL)
	if err := bad.Check(ctx); err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("a wrong token: %v", err)
	}

	h := NewHetzner("good-token", f.srv.URL)
	if err := h.Check(ctx); err != nil {
		t.Fatal(err)
	}
	opts, err := h.Options(ctx)
	if err != nil || len(opts.Locations) != 1 || len(opts.Sizes) != 2 {
		t.Fatalf("options: %+v %v", opts, err)
	}
	if opts.Sizes[0].Name != "cx22" || opts.Sizes[0].MonthlyEUR != "4.59" || opts.Sizes[0].CPUs != 2 {
		t.Errorf("sizes are not sorted by cpus, or the price is wrong: %+v", opts.Sizes)
	}

	srv, err := h.CreateServer(ctx, ServerSpec{Name: "prod-1", Size: "cx22", Location: "fsn1", Image: "ubuntu-24.04",
		UserData: "#cloud-config\n", Cluster: "prod"})
	if err != nil || srv.ID != "101" || srv.Running {
		t.Fatalf("create: %+v %v", srv, err)
	}
	c := f.created[0]
	labels, _ := c["labels"].(map[string]any)
	pub, _ := c["public_net"].(map[string]any)
	if c["name"] != "prod-1" || c["server_type"] != "cx22" || c["location"] != "fsn1" || c["image"] != "ubuntu-24.04" ||
		c["user_data"] != "#cloud-config\n" || labels["minikloud-cluster"] != "prod" || pub["enable_ipv6"] != false {
		t.Fatalf("create body: %v", c)
	}
	if got, _ := h.GetServer(ctx, "101"); got.Running {
		t.Error("running on the first look")
	}
	if got, err := h.GetServer(ctx, "101"); err != nil || !got.Running || got.IP != "203.0.113.1" {
		t.Fatalf("get: %+v %v", got, err)
	}

	// The firewall is created once, then its rules are set.
	fw := Firewall{Cluster: "prod", Public: []int{22, 80}, PeerTCP: []int{6443}, PeerUDP: []int{8472}, Peers: []string{"203.0.113.1"}}
	if err := h.SetFirewall(ctx, fw); err != nil {
		t.Fatal(err)
	}
	if len(f.firewalls) != 1 {
		t.Fatalf("firewalls: %v", f.firewalls)
	}
	for _, created := range f.firewalls {
		apply, _ := json.Marshal(created["apply_to"])
		if created["name"] != "minikloud-prod" || !strings.Contains(string(apply), `"selector":"minikloud-cluster=prod"`) {
			t.Fatalf("firewall: %v", created)
		}
	}
	fw.Peers = []string{"203.0.113.1", "203.0.113.2"}
	if err := h.SetFirewall(ctx, fw); err != nil || len(f.firewalls) != 1 {
		t.Fatalf("second set: %v %v", err, f.firewalls)
	}
	for _, raw := range f.rules {
		text, _ := json.Marshal(raw)
		var rules []struct {
			Protocol  string   `json:"protocol"`
			Port      string   `json:"port"`
			SourceIPs []string `json:"source_ips"`
		}
		if err := json.Unmarshal(text, &rules); err != nil {
			t.Fatal(err)
		}
		open := map[string][]string{}
		for _, r := range rules {
			open[r.Protocol+"/"+r.Port] = r.SourceIPs
		}
		world := "0.0.0.0/0,::/0"
		peers := "203.0.113.1/32,203.0.113.2/32"
		// The k3s ports are open to the peers and not to the world.
		for key, want := range map[string]string{"tcp/22": world, "tcp/80": world, "icmp/": world, "tcp/6443": peers, "udp/8472": peers} {
			if got := strings.Join(open[key], ","); got != want {
				t.Errorf("%s is open to %q, want %q", key, got, want)
			}
		}
	}
	if err := h.DeleteFirewall(ctx, "prod", ""); err != nil || len(f.firewalls) != 0 {
		t.Fatalf("delete firewall: %v %v", err, f.firewalls)
	}
	if err := h.DeleteFirewall(ctx, "prod", ""); err != nil {
		t.Fatalf("deleting a firewall that is gone: %v", err)
	}

	if err := h.DeleteServer(ctx, "101"); err != nil {
		t.Fatal(err)
	}
	if err := h.DeleteServer(ctx, "101"); err != nil {
		t.Fatalf("a server that is already gone is not an error: %v", err)
	}
	if _, err := h.GetServer(ctx, "101"); !IsNotFound(err) {
		t.Fatalf("get a deleted server: %v", err)
	}
}

// fakeProvider records what the provisioner asks of a provider.
type fakeProvider struct {
	mu           sync.Mutex
	created      []ServerSpec
	deleted      []string
	firewalls    []Firewall
	firewallGone []string
	firewallBusy int // refuse this many deletes first, as a provider does while a server goes
	failCreateAt int // 1-based; 0 never
	neverRuns    bool
	next         int
	// gone and stopped are servers that vanished, or are not running, at the provider.
	gone, stopped map[string]bool
}

func (p *fakeProvider) Check(context.Context) error { return nil }
func (p *fakeProvider) Options(context.Context) (Options, error) {
	return Options{Locations: []Location{{Name: "fsn1"}}}, nil
}
func (p *fakeProvider) CreateServer(_ context.Context, s ServerSpec) (Server, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failCreateAt > 0 && len(p.created)+1 == p.failCreateAt {
		return Server{}, errors.New("quota exceeded")
	}
	p.created = append(p.created, s)
	p.next++
	return Server{ID: fmt.Sprint(900 + p.next)}, nil
}
func (p *fakeProvider) GetServer(_ context.Context, id string) (Server, error) {
	p.mu.Lock()
	gone, stopped := p.gone[id], p.stopped[id]
	p.mu.Unlock()
	if gone {
		return Server{}, &APIError{Status: 404, Message: "server not found"}
	}
	if stopped {
		return Server{ID: id, IP: "198.51.100.9"}, nil
	}
	if p.neverRuns {
		return Server{ID: id}, nil
	}
	n := 0
	fmt.Sscanf(id, "%d", &n)
	return Server{ID: id, IP: fmt.Sprintf("198.51.100.%d", n-900), Running: true}, nil
}
func (p *fakeProvider) DeleteServer(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted = append(p.deleted, id)
	return nil
}
func (p *fakeProvider) SetFirewall(_ context.Context, f Firewall) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.firewalls = append(p.firewalls, f)
	return nil
}
func (p *fakeProvider) SSHUser() string { return "root" }
func (p *fakeProvider) DeleteFirewall(_ context.Context, c, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.firewallBusy > 0 {
		p.firewallBusy--
		return errors.New("resource in use")
	}
	p.firewallGone = append(p.firewallGone, c)
	return nil
}

// fakeNodes answers the node manager's part: SSH is up after a few looks, and
// k3s installs.
type fakeNodes struct {
	st        *store.Store
	checks    map[int64]int
	installed []string
	failFor   string
	// neverOnline keeps SSH from ever answering.
	neverOnline bool
	// joined are the nodes put on the tailnet, with the key each used.
	joined  []string
	joinErr error
	mu          sync.Mutex
}

func (n *fakeNodes) PublicKey() string { return "ssh-ed25519 AAAAminikloudkey minikloud" }
func (n *fakeNodes) Check(ctx context.Context, id int64) (store.Node, error) {
	n.mu.Lock()
	n.checks[id]++
	c := n.checks[id]
	n.mu.Unlock()
	node, err := n.st.Node(ctx, id)
	if c >= 3 && !n.neverOnline {
		node.Status = store.NodeOnline
	} else {
		node.Status, node.LastError = store.NodeOffline, "connection refused"
	}
	return node, err
}
func (n *fakeNodes) JoinTailnet(ctx context.Context, id int64, key string, log io.Writer) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.joinErr != nil {
		return "", n.joinErr
	}
	node, err := n.st.Node(ctx, id)
	if err != nil {
		return "", err
	}
	n.joined = append(n.joined, node.Name+":"+key+"@"+node.Host)
	return fmt.Sprintf("100.64.0.%d", len(n.joined)), nil
}
func (n *fakeNodes) StartK3sInstall(ctx context.Context, id int64) (store.Job, error) {
	job, role, err := n.st.StartK3sInstall(ctx, id)
	if err != nil {
		return store.Job{}, err
	}
	node, _ := n.st.Node(ctx, id)
	n.mu.Lock()
	n.installed = append(n.installed, node.Name+":"+role)
	n.mu.Unlock()
	go func() {
		var jerr error
		n.mu.Lock()
		fail := n.failFor == node.Name
		n.mu.Unlock()
		if fail {
			jerr = errors.New("download failed")
			_ = n.st.SetNodeK3s(context.Background(), id, role, store.K3sFailed, "")
		} else {
			_ = n.st.SetNodeK3s(context.Background(), id, role, store.K3sInstalled, "v1")
		}
		_ = n.st.FinishJob(context.Background(), job.ID, jerr)
	}()
	return job, nil
}
func (n *fakeNodes) RunJob(job store.Job, _ time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error)) {
	var log strings.Builder
	err := fn(context.Background(), &log)
	_ = n.st.AppendJobLog(context.Background(), job.ID, log.String())
	after(context.Background(), err)
	_ = n.st.FinishJob(context.Background(), job.ID, err)
}

func newProvisioner(t *testing.T, prov *fakeProvider) (*Provisioner, *fakeNodes, *store.Store, store.Cluster, store.CloudAccount) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	nodes := &fakeNodes{st: st, checks: map[int64]int{}}
	p := NewProvisioner(st, nodes, box)
	p.provider = func(kind, token string) (Provider, error) {
		if kind != Hetzner {
			return nil, fmt.Errorf("unknown cloud provider %q", kind)
		}
		if token != "good-token" {
			return nil, errors.New("bad token reached the provider")
		}
		return prov, nil
	}
	p.poll = time.Millisecond
	acct, err := p.AddAccount(ctx, "hz", Hetzner, "good-token")
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateCluster(ctx, "prod", "tok")
	if err != nil {
		t.Fatal(err)
	}
	return p, nodes, st, c, acct
}

func waitJob(t *testing.T, st *store.Store, id int64) store.Job {
	t.Helper()
	for i := 0; i < 2000; i++ {
		j, err := st.Job(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != store.JobRunning {
			return j
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the job did not finish")
	return store.Job{}
}

func TestAccountToken(t *testing.T) {
	prov := &fakeProvider{}
	p, _, st, _, acct := newProvisioner(t, prov)
	ctx := context.Background()
	got, _ := st.CloudAccount(ctx, acct.ID)
	if strings.Contains(string(got.Token), "good-token") {
		t.Fatal("the token is stored in the clear")
	}
	if _, err := p.AddAccount(ctx, "Bad Name", Hetzner, "good-token"); err == nil {
		t.Error("a bad account name was accepted")
	}
	if _, err := p.AddAccount(ctx, "other", "nowhere", "good-token"); err == nil {
		t.Error("an unknown provider was accepted")
	}
	if _, err := p.AddAccount(ctx, "other", Hetzner, "short"); err == nil {
		t.Error("a short token was accepted")
	}
}

func TestProvisionCreatesNodesAndInstallsK3s(t *testing.T) {
	prov := &fakeProvider{}
	p, nodes, st, c, acct := newProvisioner(t, prov)
	ctx := context.Background()

	job, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, st, job.ID)
	if j.Status != store.JobSucceeded {
		t.Fatalf("job: %s %s\n%s", j.Status, j.Error, j.Log)
	}

	if len(prov.created) != 2 || prov.created[0].Name != "prod-1" || prov.created[1].Name != "prod-2" ||
		prov.created[0].Cluster != "prod" || prov.created[0].Image != "ubuntu-24.04" {
		t.Fatalf("servers: %+v", prov.created)
	}
	if !strings.Contains(prov.created[0].UserData, "ssh-ed25519 AAAAminikloudkey minikloud") || !strings.HasPrefix(prov.created[0].UserData, "#cloud-config") {
		t.Errorf("user data does not install minikloud's key:\n%s", prov.created[0].UserData)
	}

	clusterNodes, _ := st.CloudNodesOf(ctx, c.ID)
	if len(clusterNodes) != 2 || clusterNodes[0].Host != "198.51.100.1" || clusterNodes[0].Username != "root" || clusterNodes[0].Port != 22 {
		t.Fatalf("nodes: %+v", clusterNodes)
	}
	if cs, err := st.CloudServerOf(ctx, clusterNodes[0].ID); err != nil || cs.ProviderID != "901" {
		t.Fatalf("cloud server: %+v %v", cs, err)
	}
	if strings.Join(nodes.installed, ",") != "prod-1:server,prod-2:agent" {
		t.Errorf("k3s installs: %v", nodes.installed)
	}
	// SSH was not up at first; the job waited rather than failing.
	if nodes.checks[clusterNodes[0].ID] < 3 {
		t.Errorf("checks: %v", nodes.checks)
	}
	last := prov.firewalls[len(prov.firewalls)-1]
	if strings.Join(last.Peers, ",") != "198.51.100.1,198.51.100.2" || last.Cluster != "prod" {
		t.Errorf("firewall: %+v", last)
	}

	// A second request adds a server that joins the first.
	job, err = p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("second job: %s %s", j.Error, j.Log)
	}
	if prov.created[2].Name != "prod-3" || nodes.installed[2] != "prod-3:agent" {
		t.Errorf("the third server: %+v %v", prov.created, nodes.installed)
	}
}

func TestProvisionRefusals(t *testing.T) {
	prov := &fakeProvider{}
	p, _, st, c, acct := newProvisioner(t, prov)
	ctx := context.Background()
	for name, req := range map[string]Request{
		"none":          {Count: 0, Size: "cx22", Location: "fsn1"},
		"too many":      {Count: MaxServers + 1, Size: "cx22", Location: "fsn1"},
		"no size":       {Count: 1, Location: "fsn1"},
		"shell in size": {Count: 1, Size: "cx22;rm", Location: "fsn1"},
	} {
		if _, err := p.Provision(ctx, c.ID, acct.ID, req); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	byo, _ := st.CreateKubeconfigCluster(ctx, "eks", "x")
	if _, err := p.Provision(ctx, byo.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"}); err == nil {
		t.Error("servers were added to a kubeconfig cluster")
	}
	if len(prov.created) != 0 {
		t.Fatalf("a refused request created servers: %+v", prov.created)
	}
}

func TestProvisionDoesNotLeakServers(t *testing.T) {
	ctx := context.Background()

	// The second server cannot be created: the first is kept as a node, which
	// can be seen and destroyed.
	prov := &fakeProvider{failCreateAt: 2}
	p, _, st, c, acct := newProvisioner(t, prov)
	job, _ := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	j := waitJob(t, st, job.ID)
	if j.Status != store.JobFailed || !strings.Contains(j.Error, "quota exceeded") {
		t.Fatalf("job: %s %q", j.Status, j.Error)
	}
	if left, _ := st.CloudNodesOf(ctx, c.ID); len(left) != 1 || len(prov.deleted) != 0 {
		t.Fatalf("nodes %d, deleted %v", len(left), prov.deleted)
	}

	// A server that never starts is deleted again: nothing keeps billing.
	prov2 := &fakeProvider{neverRuns: true}
	p2, _, st2, c2, acct2 := newProvisioner(t, prov2)
	p2.runningWait = 30 * time.Millisecond
	job, _ = p2.Provision(ctx, c2.ID, acct2.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	j = waitJob(t, st2, job.ID)
	if j.Status != store.JobFailed || !strings.Contains(j.Error, "did not start") || len(prov2.deleted) != 1 || prov2.deleted[0] != "901" {
		t.Fatalf("a server that never started: %s %q deleted=%v", j.Status, j.Error, prov2.deleted)
	}
	if left, _ := st2.CloudNodesOf(ctx, c2.ID); len(left) != 0 {
		t.Fatalf("a node was left for a deleted server: %+v", left)
	}

	// SSH that never comes up keeps the node: the server exists and is
	// billed, so it stays in the list, where it can be retried or destroyed.
	prov3 := &fakeProvider{}
	p3, n3, st3, c3, acct3 := newProvisioner(t, prov3)
	p3.sshWait = 30 * time.Millisecond
	n3.checks = map[int64]int{}
	n3.neverOnline = true
	job, _ = p3.Provision(ctx, c3.ID, acct3.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	j = waitJob(t, st3, job.ID)
	if j.Status != store.JobFailed || !strings.Contains(j.Error, "SSH did not come up") || len(prov3.deleted) != 0 {
		t.Fatalf("ssh never up: %s %q deleted=%v", j.Status, j.Error, prov3.deleted)
	}
	if left, _ := st3.CloudNodesOf(ctx, c3.ID); len(left) != 1 {
		t.Fatalf("nodes: %+v", left)
	}
}

func TestDestroy(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{}
	p, _, st, c, acct := newProvisioner(t, prov)
	job, _ := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("%s %s", j.Error, j.Log)
	}
	nodes, _ := st.CloudNodesOf(ctx, c.ID)

	// A machine minikloud did not create is not its to delete.
	own, _ := st.CreateNode(ctx, store.Node{Name: "mine", Host: "10.0.0.9", Port: 22, Username: "root"})
	if err := p.Destroy(ctx, own.ID); err == nil || !strings.Contains(err.Error(), "did not create") {
		t.Fatalf("destroy a machine of the user's: %v", err)
	}

	// Apps keep their data on the servers.
	app, err := st.CreateApp(ctx, "shop", c.ID, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Destroy(ctx, nodes[1].ID); err == nil || !strings.Contains(err.Error(), "delete the apps first") {
		t.Fatalf("destroy with apps: %v", err)
	}
	if len(prov.deleted) != 0 {
		t.Fatalf("a refused destroy deleted %v", prov.deleted)
	}
	if err := st.DeleteApp(ctx, app.ID); err != nil {
		t.Fatal(err)
	}

	if err := p.Destroy(ctx, nodes[1].ID); err != nil {
		t.Fatal(err)
	}
	if len(prov.deleted) != 1 || prov.deleted[0] != "902" {
		t.Fatalf("deleted at the provider: %v", prov.deleted)
	}
	left, _ := st.CloudNodesOf(ctx, c.ID)
	if len(left) != 1 || len(prov.firewallGone) != 0 {
		t.Fatalf("after the first: %d nodes, firewall gone %v", len(left), prov.firewallGone)
	}
	if last := prov.firewalls[len(prov.firewalls)-1]; strings.Join(last.Peers, ",") != "198.51.100.1" {
		t.Errorf("the destroyed server is still a peer: %+v", last)
	}

	// The cluster's server goes: no server, no kubeconfig, and the last
	// server takes the firewall with it, even if the provider is busy first.
	prov.firewallBusy = 3
	if err := p.Destroy(ctx, nodes[0].ID); err != nil {
		t.Fatal(err)
	}
	c2, _ := st.Cluster(ctx, c.ID)
	if c2.ServerNodeID != nil || c2.Kubeconfig != "" || len(prov.firewallGone) != 1 || prov.firewallGone[0] != "prod" {
		t.Fatalf("cluster after: %+v, firewall gone %v", c2, prov.firewallGone)
	}
}

func saveTailscaleKey(t *testing.T, p *Provisioner, key string) {
	t.Helper()
	sealed, err := p.box.Seal([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.store.SetTailscaleKey(context.Background(), sealed); err != nil {
		t.Fatal(err)
	}
}

func TestProvisionOnTailnet(t *testing.T) {
	prov := &fakeProvider{}
	p, nodes, st, c, acct := newProvisioner(t, prov)
	ctx := context.Background()
	req := Request{Count: 2, Size: "cx22", Location: "fsn1", Tailscale: true}

	// No key saved: refused before anything is created.
	if _, err := p.Provision(ctx, c.ID, acct.ID, req); err == nil || !strings.Contains(err.Error(), "Tailscale auth key") {
		t.Fatalf("without a key: %v", err)
	}
	if len(prov.created) != 0 {
		t.Fatalf("servers were created without a key: %+v", prov.created)
	}

	saveTailscaleKey(t, p, "tskey-auth-secret")
	job, err := p.Provision(ctx, c.ID, acct.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, st, job.ID)
	if j.Status != store.JobSucceeded {
		t.Fatalf("job: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	if strings.Contains(prov.created[0].UserData, "tskey") {
		t.Errorf("the auth key is in the user data, where any process on the server can read it:\n%s", prov.created[0].UserData)
	}
	if got := strings.Join(nodes.joined, ","); got != "prod-1:tskey-auth-secret@198.51.100.1,prod-2:tskey-auth-secret@198.51.100.2" {
		t.Errorf("joined: %s", got)
	}
	ns, _ := st.CloudNodesOf(ctx, c.ID)
	if len(ns) != 2 || ns[0].Host != "100.64.0.1" || ns[0].PublicHost != "198.51.100.1" || ns[1].Host != "100.64.0.2" {
		t.Fatalf("nodes: %+v", ns)
	}
	if strings.Join(nodes.installed, ",") != "prod-1:server,prod-2:agent" {
		t.Errorf("k3s installs: %v", nodes.installed)
	}
	if cl, _ := st.Cluster(ctx, c.ID); !cl.Tailscale {
		t.Error("the cluster is not marked as on the tailnet")
	}

	// SSH is open while the servers are put on the tailnet, and closed at the end.
	has := func(f Firewall, port int) bool {
		for _, x := range f.Public {
			if x == port {
				return true
			}
		}
		return false
	}
	first, last := prov.firewalls[0], prov.firewalls[len(prov.firewalls)-1]
	if !has(first, 22) || has(last, 22) || !has(last, 80) || !has(last, 443) || len(last.PeerTCP) != 0 || len(last.PeerUDP) != 0 {
		t.Errorf("firewalls:\nfirst %+v\nlast  %+v", first, last)
	}

	// A server added later is put on the tailnet too, without asking again.
	job, err = p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJob(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("second job: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	ns, _ = st.CloudNodesOf(ctx, c.ID)
	if len(ns) != 3 || ns[2].Host != "100.64.0.3" || nodes.installed[2] != "prod-3:agent" {
		t.Fatalf("third node: %+v %v", ns, nodes.installed)
	}
	if last := prov.firewalls[len(prov.firewalls)-1]; has(last, 22) {
		t.Errorf("SSH was left open: %+v", last)
	}
}

func TestTailscaleRefusals(t *testing.T) {
	prov := &fakeProvider{}
	p, _, st, c, acct := newProvisioner(t, prov)
	ctx := context.Background()
	saveTailscaleKey(t, p, "tskey-auth-secret")

	// A cluster with servers at their public addresses cannot be moved over.
	job, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, st, job.ID)
	if _, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1", Tailscale: true}); err == nil || !strings.Contains(err.Error(), "first servers") {
		t.Fatalf("a cluster with servers: %v", err)
	}
	if cl, _ := st.Cluster(ctx, c.ID); cl.Tailscale {
		t.Error("the cluster was marked")
	}
}

func TestTailnetUnreachableIsRetriedLater(t *testing.T) {
	prov := &fakeProvider{}
	p, nodes, st, c, acct := newProvisioner(t, prov)
	ctx := context.Background()
	saveTailscaleKey(t, p, "tskey-auth-secret")
	nodes.joinErr = errors.New("tailscale could not join the tailnet: is the auth key valid, reusable and not expired?")
	job, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1", Tailscale: true})
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, st, job.ID)
	if j.Status != store.JobFailed || !strings.Contains(j.Error, "join the tailnet on prod-1") {
		t.Fatalf("job: %s %s", j.Status, j.Error)
	}
	// The server exists and SSH to it is still open, so a retry can finish.
	if last := prov.firewalls[len(prov.firewalls)-1]; len(last.Public) != 3 {
		t.Errorf("firewall closed before the server was on the tailnet: %+v", last)
	}
}

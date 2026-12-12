package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
	"minikloud/internal/tfstate"
)

func TestHCLString(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:            `"plain"`,
		"a\nb":             `"a\nb"`,
		`say "hi"`:         `"say \"hi\""`,
		`C:\dir`:           `"C:\\dir"`,
		`${var.x}`:         `"$${var.x}"`,
		`%{if x}y%{endif}`: `"%%{if x}y%%{endif}"`,
		`50% off $5`:       `"50% off $5"`,
	} {
		if got := hclString(in); got != want {
			t.Errorf("hclString(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestHetznerHCL(t *testing.T) {
	d := Desired{Cluster: "prod", Location: "fsn1", Rules: rules,
		Servers: []Machine{
			{Name: "prod-2", Size: "cx22", Image: "ubuntu-24.04", UserData: "#cloud-config\nkey: ${x}\n"},
			{Name: "prod-1", ID: "5", IP: "198.51.100.1", Size: "cx22"},
		}}
	hcl := hetznerHCL(d)
	for _, want := range []string{
		`cluster = "prod"`, `location  = "fsn1"`,
		`"prod-1" = {`, `"prod-2" = {`,
		`user_data = "#cloud-config\nkey: $${x}\n"`,
		`image     = "ubuntu-24.04"`, // the default for a server that exists
		`ignore_changes = [user_data, image, ssh_keys, location, public_net]`,
		`name   = "minikloud-${local.cluster}"`,
		`port       = "22"`, `port       = "6443"`, `protocol   = "udp"`,
		`label_selector = "minikloud-cluster=${local.cluster}"`,
	} {
		if !strings.Contains(hcl, want) {
			t.Errorf("the HCL lacks %q:\n%s", want, hcl)
		}
	}
	if strings.Index(hcl, `"prod-1" = {`) > strings.Index(hcl, `"prod-2" = {`) {
		t.Error("servers are not in a stable order")
	}
	// No servers: the servers are gone, and so is the firewall.
	if got := hetznerHCL(Desired{Cluster: "prod", Location: "fsn1"}); strings.Contains(got, "hcloud_firewall") || !strings.Contains(got, `resource "hcloud_server" "node"`) {
		t.Errorf("an empty cluster:\n%s", got)
	}
}

func TestStateName(t *testing.T) {
	for in, want := range map[string]string{"prod": "cluster-prod", "My_Cluster 2": "cluster-my-cluster-2"} {
		if got := StateName(in); got != want {
			t.Errorf("StateName(%q) = %q, want %q", in, got, want)
		}
	}
}

// hcloudToken is the length the hcloud provider insists on.
var hcloudToken = strings.Repeat("a", 64)

// hcloudFake is enough of the Hetzner Cloud API for the hcloud Terraform
// provider to create, read and delete servers and a firewall.
type hcloudFake struct {
	mu        sync.Mutex
	srv       *httptest.Server
	servers   map[int64]map[string]any
	firewalls map[int64]map[string]any
	next      int64
	unknown   []string
	t         *testing.T
}

func newHcloudFake(t *testing.T) *hcloudFake {
	f := &hcloudFake{servers: map[int64]map[string]any{}, firewalls: map[int64]map[string]any{}, next: 100, t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *hcloudFake) reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

var okAction = map[string]any{"id": 1, "status": "success", "command": "x", "progress": 100, "started": "2026-01-01T00:00:00+00:00",
	"finished": "2026-01-01T00:00:01+00:00", "error": nil, "resources": []any{}}

func (f *hcloudFake) serverJSON(id int64) map[string]any {
	s := f.servers[id]
	return map[string]any{"id": id, "name": s["name"], "status": "running", "created": "2026-01-01T00:00:00+00:00",
		"public_net": map[string]any{"ipv4": map[string]any{"ip": fmt.Sprintf("203.0.113.%d", id-100), "blocked": false, "dns_ptr": "x"},
			"ipv6": nil, "floating_ips": []any{}, "firewalls": []any{}},
		"location": f.location(), "private_net": []any{}, "labels": s["labels"], "volumes": []any{}, "protection": map[string]bool{"delete": false, "rebuild": false},
		"rescue_enabled": false, "backup_window": nil, "datacenter": f.datacenter(), "image": f.image(), "iso": nil,
		"server_type": f.serverType(), "included_traffic": 0, "ingoing_traffic": 0, "outgoing_traffic": 0, "primary_disk_size": 40,
		"placement_group": nil, "load_balancers": []any{}}
}

func (f *hcloudFake) location() map[string]any {
	return map[string]any{"id": 1, "name": "fsn1", "description": "Falkenstein", "country": "DE", "city": "Falkenstein",
		"latitude": 50.47, "longitude": 12.37, "network_zone": "eu-central"}
}
func (f *hcloudFake) datacenter() map[string]any {
	return map[string]any{"id": 1, "name": "fsn1-dc14", "description": "x", "location": f.location(),
		"server_types": map[string]any{"supported": []int{1}, "available": []int{1}, "available_for_migration": []int{1}}}
}
func (f *hcloudFake) image() map[string]any {
	return map[string]any{"id": 7, "type": "system", "status": "available", "name": "ubuntu-24.04", "description": "Ubuntu 24.04",
		"os_flavor": "ubuntu", "os_version": "24.04", "architecture": "x86", "created": "2026-01-01T00:00:00+00:00",
		"protection": map[string]bool{"delete": false}, "labels": map[string]string{}, "rapid_deploy": true, "deprecated": nil, "deleted": nil}
}
func (f *hcloudFake) serverType() map[string]any {
	return map[string]any{"id": 1, "name": "cx22", "description": "CX22", "cores": 2, "memory": 4, "disk": 40, "storage_type": "local",
		"cpu_type": "shared", "architecture": "x86", "deprecated": nil, "deprecation": nil, "prices": []any{}}
}

func (f *hcloudFake) firewallJSON(id int64) map[string]any {
	fw := f.firewalls[id]
	return map[string]any{"id": id, "name": fw["name"], "labels": fw["labels"], "rules": fw["rules"], "applied_to": appliedTo(fw["apply_to"]), "created": "2026-01-01T00:00:00+00:00"}
}

// appliedTo is what the API says a firewall applies to: what it was created with.
func appliedTo(v any) any {
	if v == nil {
		return []any{}
	}
	return v
}

func (f *hcloudFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+hcloudToken {
		f.reply(w, 401, map[string]any{"error": map[string]any{"code": "unauthorized", "message": "unable to authenticate"}})
		return
	}
	var body map[string]any
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&body)
	}
	p, q := r.URL.Path, r.URL.Query()
	meta := map[string]any{"pagination": map[string]any{"page": 1, "per_page": 50, "previous_page": nil, "next_page": nil, "last_page": 1, "total_entries": 1}}
	id := func(prefix string) int64 {
		n, _ := strconv.ParseInt(strings.Split(strings.TrimPrefix(p, prefix), "/")[0], 10, 64)
		return n
	}
	switch {
	case r.Method == "GET" && p == "/actions":
		f.reply(w, 200, map[string]any{"actions": []any{okAction}, "meta": meta})
	case r.Method == "GET" && strings.HasPrefix(p, "/actions/"):
		f.reply(w, 200, map[string]any{"action": okAction})
	case r.Method == "GET" && p == "/locations":
		f.reply(w, 200, map[string]any{"locations": []any{f.location()}, "meta": meta})
	case r.Method == "GET" && p == "/server_types":
		f.reply(w, 200, map[string]any{"server_types": []any{f.serverType()}, "meta": meta})
	case r.Method == "GET" && p == "/images":
		f.reply(w, 200, map[string]any{"images": []any{f.image()}, "meta": meta})
	case r.Method == "GET" && p == "/ssh_keys":
		f.reply(w, 200, map[string]any{"ssh_keys": []any{}, "meta": meta})
	case r.Method == "POST" && p == "/servers":
		f.next++
		f.servers[f.next] = body
		f.reply(w, 201, map[string]any{"server": f.serverJSON(f.next), "action": okAction, "next_actions": []any{}, "root_password": nil})
	case r.Method == "GET" && p == "/servers":
		out := []any{}
		for sid, s := range f.servers {
			if n := q.Get("name"); n == "" || s["name"] == n {
				out = append(out, f.serverJSON(sid))
			}
		}
		f.reply(w, 200, map[string]any{"servers": out, "meta": meta})
	case r.Method == "GET" && strings.HasPrefix(p, "/servers/"):
		if _, ok := f.servers[id("/servers/")]; !ok {
			f.reply(w, 404, map[string]any{"error": map[string]any{"code": "not_found", "message": "server not found"}})
			return
		}
		f.reply(w, 200, map[string]any{"server": f.serverJSON(id("/servers/"))})
	case r.Method == "DELETE" && strings.HasPrefix(p, "/servers/"):
		delete(f.servers, id("/servers/"))
		f.reply(w, 200, map[string]any{"action": okAction})
	case r.Method == "POST" && p == "/firewalls":
		f.next++
		f.firewalls[f.next] = body
		f.reply(w, 201, map[string]any{"firewall": f.firewallJSON(f.next), "actions": []any{okAction}})
	case r.Method == "GET" && p == "/firewalls":
		out := []any{}
		for fid, fw := range f.firewalls {
			if n := q.Get("name"); n == "" || fw["name"] == n {
				out = append(out, f.firewallJSON(fid))
			}
		}
		f.reply(w, 200, map[string]any{"firewalls": out, "meta": meta})
	case r.Method == "GET" && strings.HasPrefix(p, "/firewalls/"):
		if _, ok := f.firewalls[id("/firewalls/")]; !ok {
			f.reply(w, 404, map[string]any{"error": map[string]any{"code": "not_found", "message": "firewall not found"}})
			return
		}
		f.reply(w, 200, map[string]any{"firewall": f.firewallJSON(id("/firewalls/"))})
	case r.Method == "POST" && strings.HasSuffix(p, "/actions/set_rules"):
		f.firewalls[id("/firewalls/")]["rules"] = body["rules"]
		f.reply(w, 201, map[string]any{"actions": []any{okAction}})
	case r.Method == "POST" && strings.HasSuffix(p, "/actions/apply_to_resources"):
		f.reply(w, 201, map[string]any{"actions": []any{okAction}})
	case r.Method == "PUT" && strings.HasPrefix(p, "/servers/"):
		sid := id("/servers/")
		if labels, ok := body["labels"]; ok {
			f.servers[sid]["labels"] = labels
		}
		f.reply(w, 200, map[string]any{"server": f.serverJSON(sid)})
	case r.Method == "PUT" && strings.HasPrefix(p, "/firewalls/"):
		for k, v := range body {
			f.firewalls[id("/firewalls/")][k] = v
		}
		f.reply(w, 200, map[string]any{"firewall": f.firewallJSON(id("/firewalls/"))})
	case r.Method == "DELETE" && strings.HasPrefix(p, "/firewalls/"):
		delete(f.firewalls, id("/firewalls/"))
		w.WriteHeader(204)
	default:
		f.unknown = append(f.unknown, r.Method+" "+r.URL.RequestURI())
		f.reply(w, 404, map[string]any{"error": map[string]any{"code": "not_found", "message": "no route " + r.Method + " " + p}})
	}
}

func TestTerraformDriverAgainstFake(t *testing.T) {
	if os.Getenv("MK_E2E_TERRAFORM") == "" {
		t.Skip("set MK_E2E_TERRAFORM=1 to run Terraform against a fake Hetzner API; it downloads the hcloud provider")
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("no terraform")
	}
	fake := newHcloudFake(t)
	t.Setenv("MINIKLOUD_HETZNER_API", fake.srv.URL)
	ctx := context.Background()

	st, err := store.Open(filepath.Join(t.TempDir(), "mk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secrets.New(make([]byte, 32))
	states := tfstate.New(st, box)
	nodes := &fakeNodes{st: st, checks: map[int64]int{}}
	p := NewProvisioner(st, nodes, box).WithTerraform(&Terraform{Bin: bin, Dir: os.Getenv("MK_E2E_TERRAFORM_DIR"), States: states})
	if p.tf.Dir == "" {
		p.tf.Dir = t.TempDir()
	}
	p.poll = time.Millisecond
	acct, err := p.AddAccount(ctx, "hz", Hetzner, hcloudToken)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := st.CreateCluster(ctx, "prod", "tok")

	job, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	if err != nil {
		t.Fatal(err)
	}
	j := waitJobLong(t, st, job.ID)
	if j.Status != store.JobSucceeded {
		t.Fatalf("job: %s %s\n%s\nunknown routes: %v", j.Status, j.Error, j.Log, fake.unknown)
	}
	if len(fake.servers) != 2 || len(fake.firewalls) != 1 {
		t.Fatalf("at the provider: %d servers, %d firewalls", len(fake.servers), len(fake.firewalls))
	}
	cn, _ := st.CloudNodesOf(ctx, c.ID)
	if len(cn) != 2 || cn[0].Name != "prod-1" || cn[1].Name != "prod-2" {
		t.Fatalf("nodes: %+v", cn)
	}
	// Terraform creates servers side by side, so which one got which id is
	// its own business: each node must point at its own server.
	for _, n := range cn {
		cs, _ := st.CloudServerOf(ctx, n.ID)
		id, _ := strconv.Atoi(cs.ProviderID)
		if cs.Driver != DriverTerraform || cs.Size != "cx22" || n.Host != fmt.Sprintf("203.0.113.%d", id-100) || fake.servers[int64(id)]["name"] != n.Name {
			t.Fatalf("cloud server of %s: %+v at %s", n.Name, cs, n.Host)
		}
	}

	// The servers are in the state minikloud keeps, where Terraform can reach them too.
	raw, err := states.Read(ctx, StateName("prod"))
	if err != nil || !strings.Contains(string(raw), `"hcloud_server"`) || !strings.Contains(string(raw), `"hcloud_firewall"`) {
		t.Fatalf("state: %v %s", err, raw)
	}
	for _, fw := range fake.firewalls {
		if b, _ := json.Marshal(fw["rules"]); !strings.Contains(string(b), "203.0.113.1/32") || !strings.Contains(string(b), "203.0.113.2/32") {
			t.Errorf("the servers are not peers in the firewall: %s", b)
		}
	}

	// A server that vanishes at the provider is drift: Terraform's plan says so,
	// and nothing is created or deleted to put it right.
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("after provisioning: %+v", s)
	}
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("a look at servers that are fine: %+v", s)
	}
	var vanished int64
	for id := range fake.servers {
		vanished = id
	}
	saved := fake.servers[vanished]
	fake.mu.Lock()
	delete(fake.servers, vanished)
	fake.mu.Unlock()
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudDrifted || !strings.Contains(s.Message, "terraform: hcloud_server.node") {
		t.Fatalf("a vanished server: %+v", s)
	}
	if len(fake.servers) != 1 {
		t.Fatalf("looking changed the provider: %d servers", len(fake.servers))
	}
	fake.mu.Lock()
	fake.servers[vanished] = saved
	fake.mu.Unlock()
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("back again: %+v", s)
	}
	if s, _ := states.Get(ctx, StateName("prod")); s.Locked() {
		t.Fatal("a look left the state locked")
	}

	before := map[int64]bool{}
	for id := range fake.servers {
		before[id] = true
	}

	// What minikloud hands over is what it runs: against the same state,
	// Terraform sees nothing to change.
	files, err := p.Export(ctx, c.ID, "http://minikloud.example/api/tfstate/"+StateName("prod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files["backend.tf"], `backend "http"`) || !strings.Contains(files["backend.tf"], "tfstate/cluster-prod/lock") {
		t.Errorf("backend.tf:\n%s", files["backend.tf"])
	}
	plan := t.TempDir()
	if err := os.WriteFile(filepath.Join(plan, "main.tf"), []byte(files["main.tf"]), 0o600); err != nil {
		t.Fatal(err)
	}
	stored, _ := states.Read(ctx, StateName("prod"))
	if err := os.WriteFile(filepath.Join(plan, "terraform.tfstate"), stored, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-no-color", "-input=false"}, {"plan", "-no-color", "-input=false", "-detailed-exitcode"}} {
		cmd := exec.Command(bin, args...)
		cmd.Dir = plan
		cmd.Env = append(os.Environ(), "HCLOUD_TOKEN="+hcloudToken, "HCLOUD_ENDPOINT="+fake.srv.URL, "TF_PLUGIN_CACHE_DIR="+filepath.Join(p.tf.Dir, "plugins"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("terraform %s on the exported files: %v\n%s", args[0], err, out)
		}
	}

	// Adding a server leaves the first two alone and opens the firewall to it.
	job, _ = p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("second job: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	if len(fake.servers) != 3 {
		t.Fatalf("servers: %d", len(fake.servers))
	}
	for id := range before {
		if _, ok := fake.servers[id]; !ok {
			t.Fatalf("server %d was replaced when another was added", id)
		}
	}

	// Destroying one removes it and takes it out of the firewall; the last takes the firewall.
	cn, _ = st.CloudNodesOf(ctx, c.ID)
	if err := p.Destroy(ctx, cn[2].ID); err != nil {
		t.Fatal(err)
	}
	if len(fake.servers) != 2 || len(fake.firewalls) != 1 {
		t.Fatalf("after one destroy: %d servers, %d firewalls", len(fake.servers), len(fake.firewalls))
	}
	for _, n := range cn[:2] {
		if err := p.Destroy(ctx, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.servers) != 0 || len(fake.firewalls) != 0 {
		t.Fatalf("after all: %d servers, %d firewalls", len(fake.servers), len(fake.firewalls))
	}
	if left, _ := st.CloudNodesOf(ctx, c.ID); len(left) != 0 {
		t.Fatalf("nodes left: %+v", left)
	}
	if len(fake.unknown) > 0 {
		t.Logf("routes the fake does not have: %v", fake.unknown)
	}
	// The lock is released after every run.
	if s, _ := states.Get(ctx, StateName("prod")); s.Locked() {
		t.Error("the state is still locked")
	}
}

func waitJobLong(t *testing.T, st *store.Store, id int64) store.Job {
	t.Helper()
	for i := 0; i < 3000; i++ {
		j, err := st.Job(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != store.JobRunning {
			return j
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the job did not finish")
	return store.Job{}
}

var _ = io.Discard

// tfProvisioner is a Provisioner against the fake Hetzner API, with or without Terraform.
func tfProvisioner(t *testing.T, fake *hcloudFake, bin string) (*Provisioner, *tfstate.Service, *store.Store, store.Cluster, store.CloudAccount) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "mk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secrets.New(make([]byte, 32))
	states := tfstate.New(st, box)
	p := NewProvisioner(st, &fakeNodes{st: st, checks: map[int64]int{}}, box)
	if bin != "" {
		dir := os.Getenv("MK_E2E_TERRAFORM_DIR")
		if dir == "" {
			dir = t.TempDir()
		}
		p.WithTerraform(&Terraform{Bin: bin, Dir: dir, States: states})
	}
	p.poll = time.Millisecond
	acct, err := p.AddAccount(ctx, "hz", Hetzner, hcloudToken)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := st.CreateCluster(ctx, "prod", "tok")
	return p, states, st, c, acct
}

func TestTerraformTakesOverANativeCluster(t *testing.T) {
	if os.Getenv("MK_E2E_TERRAFORM") == "" {
		t.Skip("set MK_E2E_TERRAFORM=1 to run Terraform against a fake Hetzner API")
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("no terraform")
	}
	fake := newHcloudFake(t)
	t.Setenv("MINIKLOUD_HETZNER_API", fake.srv.URL)
	ctx := context.Background()

	// Made through the provider's API, as before Terraform.
	p, states, st, c, acct := tfProvisioner(t, fake, "")
	job, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("native provision: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	if len(fake.servers) != 2 || len(fake.firewalls) != 1 {
		t.Fatalf("at the provider: %d servers, %d firewalls", len(fake.servers), len(fake.firewalls))
	}
	ids := map[int64]bool{}
	for id := range fake.servers {
		ids[id] = true
	}
	var fwID int64
	for id := range fake.firewalls {
		fwID = id
	}
	cn, _ := st.CloudNodesOf(ctx, c.ID)
	if cs, _ := st.CloudServerOf(ctx, cn[0].ID); cs.Driver != DriverNative {
		t.Fatalf("setup: %+v", cs)
	}

	// Without Terraform there is nothing to take over with, and no state to export.
	if _, err := p.Adopt(ctx, c.ID); err == nil {
		t.Fatal("adopted without terraform")
	}

	p.WithTerraform(&Terraform{Bin: bin, Dir: os.Getenv("MK_E2E_TERRAFORM_DIR"), States: states})
	if p.tf.Dir == "" {
		p.tf.Dir = t.TempDir()
	}

	// What is handed over would import the servers and the firewall, and nothing else.
	files, err := p.Export(ctx, c.ID, "http://minikloud.example/api/tfstate/cluster-prod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files["main.tf"], `to = hcloud_server.node["prod-1"]`) || !strings.Contains(files["main.tf"], fmt.Sprintf(`id = "%d"`, fwID)) || files["backend.tf"] != "" {
		t.Fatalf("export of a native cluster:\n%s", files["main.tf"])
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.tf"), []byte(files["main.tf"]), 0o600)
	for _, args := range [][]string{{"init", "-no-color", "-input=false"}, {"plan", "-no-color", "-input=false"}} {
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HCLOUD_TOKEN="+hcloudToken, "HCLOUD_ENDPOINT="+fake.srv.URL, "TF_PLUGIN_CACHE_DIR="+filepath.Join(p.tf.Dir, "plugins"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("terraform %s on the export: %v\n%s", args[0], err, out)
		}
		if args[0] == "plan" && (!strings.Contains(string(out), "3 to import") || strings.Contains(string(out), "to destroy") && !strings.Contains(string(out), "0 to destroy")) {
			t.Fatalf("the export would do more than import:\n%s", out)
		}
	}

	// A server that differs from what minikloud would run (someone relabelled
	// it) is not touched: taking over stops, and nothing has changed.
	var first int64
	for id := range fake.servers {
		if first == 0 || id < first {
			first = id
		}
	}
	good := fake.servers[first]["labels"]
	fake.mu.Lock()
	fake.servers[first]["labels"] = map[string]any{"minikloud-cluster": "prod", "managed-by": "minikloud", "owner": "someone-else"}
	fake.mu.Unlock()
	job, err = p.Adopt(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobFailed || !strings.Contains(j.Error, "would change") || !strings.Contains(j.Error, "labels") {
		t.Fatalf("a changed server was taken over: %s %q", j.Status, j.Error)
	}
	if cs, _ := st.CloudServerOf(ctx, cn[0].ID); cs.Driver != DriverNative {
		t.Fatalf("a refused take-over changed the driver: %+v", cs)
	}
	if raw, _ := states.Read(ctx, StateName("prod")); strings.Contains(string(raw), `"hcloud_server"`) {
		t.Fatal("a refused take-over left servers in the state")
	}
	if l, _ := json.Marshal(fake.servers[first]["labels"]); !strings.Contains(string(l), "someone-else") {
		t.Fatalf("a refused take-over changed the server: %s", l)
	}
	fake.mu.Lock()
	fake.servers[first]["labels"] = good
	fake.mu.Unlock()

	// Taking over in minikloud.
	job, err = p.Adopt(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("adopt: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	for _, n := range cn {
		if cs, _ := st.CloudServerOf(ctx, n.ID); cs.Driver != DriverTerraform || cs.Size != "cx22" {
			t.Fatalf("after taking over: %+v", cs)
		}
	}
	for id := range ids {
		if _, ok := fake.servers[id]; !ok {
			t.Fatalf("server %d did not survive being taken over", id)
		}
	}
	if len(fake.servers) != 2 || len(fake.firewalls) != 1 {
		t.Fatalf("taking over changed the provider: %d servers, %d firewalls", len(fake.servers), len(fake.firewalls))
	}
	if raw, _ := states.Read(ctx, StateName("prod")); !strings.Contains(string(raw), `"hcloud_server"`) || !strings.Contains(string(raw), `"hcloud_firewall"`) {
		t.Fatalf("state: %s", raw)
	}
	// It is the same as if Terraform had made them: nothing to change.
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("after taking over: %+v", s)
	}

	// And from here, through Terraform: one more server, and the old ones stay.
	job, _ = p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	if j := waitJobLong(t, st, job.ID); j.Status != store.JobSucceeded {
		t.Fatalf("provision: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	if len(fake.servers) != 3 {
		t.Fatalf("servers: %d", len(fake.servers))
	}
	for id := range ids {
		if _, ok := fake.servers[id]; !ok {
			t.Fatalf("server %d was replaced", id)
		}
	}
	cn, _ = st.CloudNodesOf(ctx, c.ID)
	for _, n := range cn {
		if err := p.Destroy(ctx, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.servers) != 0 || len(fake.firewalls) != 0 {
		t.Fatalf("after destroying all: %d servers, %d firewalls", len(fake.servers), len(fake.firewalls))
	}
}

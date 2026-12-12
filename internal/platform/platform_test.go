package platform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"minikloud/internal/store"
)

func TestBundleIsConsistent(t *testing.T) {
	if err := Current.validate(); err != nil {
		t.Fatal(err)
	}
}

// Every component renders to YAML that parses, with every combination of
// add-ons, and its Helm values parse too.
func TestRenderProducesValidYAML(t *testing.T) {
	combos := [][]string{nil, {"victoria-metrics"}, {"victoria-logs"}, {"victoria-metrics", "victoria-logs", "grafana"}}
	for _, addons := range combos {
		enabled := Current.Desired(addons)
		for _, c := range Current.Components {
			r, err := Render(c, enabled)
			if err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			if strings.Contains(r.YAML, eof) {
				t.Fatalf("%s: manifest contains the heredoc delimiter", c.Name)
			}
			dec := yaml.NewDecoder(strings.NewReader(r.YAML))
			docs := 0
			for {
				var doc map[string]any
				err := dec.Decode(&doc)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatalf("%s %v: %v", c.Name, addons, err)
				}
				if doc == nil {
					continue
				}
				docs++
				if c.Helm == nil {
					continue
				}
				spec := doc["spec"].(map[string]any)
				var values map[string]any
				if err := yaml.Unmarshal([]byte(spec["valuesContent"].(string)), &values); err != nil {
					t.Fatalf("%s %v values: %v\n%s", c.Name, addons, err, spec["valuesContent"])
				}
				if spec["version"] != c.Version {
					t.Fatalf("%s: version %v", c.Name, spec["version"])
				}
			}
			if docs == 0 {
				t.Fatalf("%s: empty manifest", c.Name)
			}
		}
	}
}

func TestGrafanaFollowsAddons(t *testing.T) {
	g, _ := Current.Lookup("grafana")
	values := func(addons ...string) map[string]any {
		r, err := Render(g, Current.Desired(addons))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Spec struct {
				ValuesContent string `yaml:"valuesContent"`
			} `yaml:"spec"`
		}
		if err := yaml.Unmarshal([]byte(r.YAML), &doc); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := yaml.Unmarshal([]byte(doc.Spec.ValuesContent), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	sources := func(v map[string]any) int {
		ds := v["datasources"].(map[string]any)["datasources.yaml"].(map[string]any)["datasources"].([]any)
		return len(ds)
	}
	if n := sources(values("grafana")); n != 0 {
		t.Fatalf("no add-ons: %d data sources", n)
	}
	both := values("grafana", "victoria-metrics", "victoria-logs")
	if n := sources(both); n != 2 {
		t.Fatalf("both add-ons: %d data sources", n)
	}
	if both["plugins"] == nil {
		t.Fatal("the VictoriaLogs plugin is missing")
	}
}

func TestPlanActions(t *testing.T) {
	enabled := Current.Desired([]string{"grafana"})
	render := func(name string) Rendered {
		c, _ := Current.Lookup(name)
		r, err := Render(c, enabled)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	argo, zot, certs := render("argo-cd"), render("zot"), render("cert-manager")
	installed := []store.InstalledComponent{
		{Component: "argo-cd", Version: argo.Version, ConfigHash: argo.Hash},
		{Component: "zot", Version: "0.1.1", ConfigHash: zot.Hash},
		{Component: "cert-manager", Version: certs.Version, ConfigHash: "old"},
		{Component: "victoria-logs", Version: "0.1.0", ConfigHash: "x"},
		{Component: "retired", Version: "1", ConfigHash: "x"},
	}
	p, err := Current.MakePlan("2026.11.1", []string{"grafana"}, installed)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Action{
		"argo-cd":                   ActionNone,
		"zot":                       ActionUpgrade,
		"cert-manager":              ActionUpdate,
		"victoria-logs":             ActionRemove,
		"victoria-metrics":          ActionAbsent,
		"openbao":                   ActionAbsent,
		"forgejo":                   ActionAbsent,
		"letsencrypt":               ActionAbsent,
		"grafana":                   ActionInstall,
		"buildkit":                  ActionInstall,
		"registry-proxy":            ActionInstall,
		"system-upgrade-controller": ActionInstall,
	}
	for _, s := range p.Steps {
		if s.Action != want[s.Name] {
			t.Errorf("%s: %s, want %s", s.Name, s.Action, want[s.Name])
		}
	}
	if len(p.Unknown) != 1 || p.Unknown[0] != "retired" {
		t.Errorf("unknown = %v", p.Unknown)
	}

	var order []string
	for _, s := range p.order() {
		order = append(order, s.Name)
	}
	wantOrder := []string{"victoria-logs", "cert-manager", "argo-cd", "system-upgrade-controller", "zot", "registry-proxy", "buildkit", "grafana"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("order = %v", order)
	}
}

// The generated scripts are valid POSIX shell.
func TestScriptsParse(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	enabled := Current.Desired([]string{"victoria-metrics", "victoria-logs", "grafana"})
	for _, c := range Current.Components {
		r, err := Render(c, enabled)
		if err != nil {
			t.Fatal(err)
		}
		for kind, script := range map[string]string{"apply": applyScript(r), "remove": removeScript(r)} {
			cmd := exec.Command(sh, "-n")
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s %s: %v\n%s", kind, c.Name, err, out)
			}
		}
	}
}

type fakeRunner struct {
	mu      sync.Mutex
	scripts []string
	failOn  string
	done    chan error
}

func (f *fakeRunner) RunOnServer(_ context.Context, _ int64, script string, log io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, script)
	if f.failOn != "" && strings.Contains(script, f.failOn) {
		return errors.New("boom")
	}
	return nil
}

func (f *fakeRunner) RunJob(job store.Job, _ time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error)) {
	err := fn(context.Background(), &bytes.Buffer{})
	after(context.Background(), err)
	f.done <- err
}

func newTestStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	n, err := st.CreateNode(ctx, store.Node{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateCluster(ctx, "c1", "token")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeCluster(ctx, n.ID, &c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.StartK3sInstall(ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeK3s(ctx, n.ID, store.K3sServer, store.K3sInstalled, "v1"); err != nil {
		t.Fatal(err)
	}
	return st, c.ID
}

func TestApplyRecordsHealthyComponents(t *testing.T) {
	ctx := context.Background()
	st, clusterID := newTestStore(t)
	runner := &fakeRunner{done: make(chan error, 1), failOn: "wait_helm zot "}
	e := NewEngine(st, runner, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if _, err := st.StartPlatformJob(ctx, clusterID); err != nil {
		t.Fatal(err)
	}
	// A running job blocks a second one. Finish it by hand.
	if _, err := e.Apply(ctx, clusterID); !errors.Is(err, store.ErrPlatformBusy) {
		t.Fatalf("second job: %v", err)
	}
	if err := st.FailInterruptedJobs(ctx); err != nil {
		t.Fatal(err)
	}

	// zot fails: what came before it is recorded, the bundle is not.
	if _, err := e.Apply(ctx, clusterID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err == nil {
		t.Fatal("apply succeeded with a failing component")
	}
	p, _ := e.Plan(ctx, clusterID)
	if p.Applied != "" {
		t.Fatalf("bundle recorded after a failure: %q", p.Applied)
	}
	got := map[string]Action{}
	for _, s := range p.Steps {
		got[s.Name] = s.Action
	}
	if got["argo-cd"] != ActionNone || got["zot"] != ActionInstall || got["buildkit"] != ActionInstall {
		t.Fatalf("after a failure: %v", got)
	}

	// Run again with every component healthy.
	runner.failOn = ""
	if err := st.FailInterruptedJobs(ctx); err != nil { // the fake never finishes jobs
		t.Fatal(err)
	}
	if _, err := e.Apply(ctx, clusterID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	p, _ = e.Plan(ctx, clusterID)
	if p.Applied != Current.Version || p.Changes() != 0 {
		t.Fatalf("applied %q with %d changes", p.Applied, p.Changes())
	}

	// Turning an add-on on and off again plans an install, then a removal.
	if err := e.SetAddons(ctx, clusterID, []string{"grafana"}); err != nil {
		t.Fatal(err)
	}
	if err := e.SetAddons(ctx, clusterID, []string{"argo-cd"}); err == nil {
		t.Fatal("a required component was accepted as an add-on")
	}
	if err := st.FailInterruptedJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(ctx, clusterID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	if err := e.SetAddons(ctx, clusterID, nil); err != nil {
		t.Fatal(err)
	}
	p, _ = e.Plan(ctx, clusterID)
	for _, s := range p.Steps {
		if s.Name == "grafana" && s.Action != ActionRemove {
			t.Fatalf("grafana: %s", s.Action)
		}
	}
	runner.scripts = nil
	if err := st.FailInterruptedJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(ctx, clusterID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	// The disk check comes first, then removals before any install.
	if !strings.Contains(runner.scripts[0], "free_mb") {
		t.Fatalf("no disk check first:\n%s", runner.scripts[0])
	}
	if !strings.Contains(runner.scripts[1], "delete helmchart grafana") {
		t.Fatalf("the removal did not run first:\n%s", runner.scripts[1])
	}
}

// The disk check warns under 20 GB and stays quiet above it. df is replaced
// by a function, so the test needs no particular disk.
func TestDiskCheckScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	run := func(freeMB string) string {
		script := `df() { printf 'Filesystem 1M-blocks Used Available Capacity Mounted\n/dev/x 90000 1 ` + freeMB + ` 90%% /\n'; }` + "\n" + diskCheckScript
		cmd := exec.Command(sh, "-s")
		cmd.Stdin = strings.NewReader(script)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("free %s: %v\n%s", freeMB, err, out)
		}
		return string(out)
	}
	if out := run("5120"); !strings.Contains(out, "only 5 GB is free") {
		t.Fatalf("no warning at 5 GB: %q", out)
	}
	if out := run("30720"); out != "" {
		t.Fatalf("warning at 30 GB: %q", out)
	}
}

// The cleanup deletes what the cluster lists as evicted, in every namespace
// it is given. kq is replaced by a function, so no cluster is needed.
func TestCleanEvictedScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := cleanEvictedScript([]string{"argocd", "zot"})
	// Run the real script with its kubectl wrapper swapped for a fake.
	script = strings.Replace(script, `kq() { kubectl "$@" </dev/null; }`,
		`kq() { if [ "$3" = get ]; then echo "old-pod"; else echo "kubectl $*"; fi; }`, 1)
	cmd := exec.Command(sh, "-s")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"kubectl -n argocd delete pod old-pod", "kubectl -n zot delete pod old-pod"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(script, `.status.reason=="Evicted"`) {
		t.Error("the script does not select evicted pods")
	}
}

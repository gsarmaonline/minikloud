package gitsync

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"minikloud/internal/deploy"
	"minikloud/internal/platform"
	"minikloud/internal/secrets"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// finishRunner completes every job at once without running anything.
type finishRunner struct{ st *store.Store }

func (finishRunner) RunOnServer(context.Context, int64, string, io.Writer) error { return nil }
func (f finishRunner) RunJob(job store.Job, _ time.Duration, _ func(context.Context, io.Writer) error, after func(context.Context, error)) {
	after(context.Background(), nil)
	f.st.FinishJob(context.Background(), job.ID, nil)
}

type rig struct {
	t      *testing.T
	svc    *Service
	st     *store.Store
	de     *deploy.Engine
	remote string // bare repository
	cid    int64
}

func newRig(t *testing.T) *rig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	n, _ := st.CreateNode(ctx, store.Node{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root"})
	c, _ := st.CreateCluster(ctx, "prod", "token")
	st.SetNodeCluster(ctx, n.ID, &c.ID)
	st.StartK3sInstall(ctx, n.ID)
	st.SetNodeK3s(ctx, n.ID, store.K3sServer, store.K3sInstalled, "v1")
	box, _ := secrets.New(make([]byte, 32))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runner := finishRunner{st}
	de := deploy.NewEngine(st, runner, box, logger)
	pe := platform.NewEngine(st, runner, logger)
	if err := st.SetPlatformBundle(ctx, c.ID, platform.Current.Version); err != nil {
		t.Fatal(err)
	}
	svc := New(st, de, pe, box, t.TempDir(), nil, logger)
	svc.allowLocal = true

	remote := filepath.Join(t.TempDir(), "config.git")
	run(t, "", "git", "init", "-q", "--bare", "-b", "main", remote)
	r := &rig{t: t, svc: svc, st: st, de: de, remote: remote, cid: c.ID}
	if err := svc.Save(ctx, Settings{Repo: "file://" + remote, Branch: "main", Mode: store.GitSyncExport}); err != nil {
		t.Fatal(err)
	}
	return r
}

func run(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *rig) app(yaml string) store.App {
	r.t.Helper()
	sp, err := spec.Parse([]byte(yaml))
	if err != nil {
		r.t.Fatal(err)
	}
	a, err := r.de.Create(context.Background(), r.cid, sp)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

// edit commits changes to the repository the way a person would.
func (r *rig) edit(msg string, files map[string]string) {
	r.t.Helper()
	dir := filepath.Join(r.t.TempDir(), "clone")
	run(r.t, "", "git", "clone", "-q", r.remote, dir)
	for p, content := range files {
		full := filepath.Join(dir, p)
		if content == "" {
			os.Remove(full)
			continue
		}
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	run(r.t, dir, "git", "add", "-A")
	run(r.t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", msg)
	run(r.t, dir, "git", "push", "-q", "origin", "HEAD:main")
}

func (r *rig) switchTo(mode string) {
	r.t.Helper()
	if err := r.svc.Save(context.Background(), Settings{Repo: "file://" + r.remote, Branch: "main", Mode: mode}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) byName(ctx context.Context, name string) (store.App, error) {
	apps, err := r.st.ListApps(ctx)
	for _, a := range apps {
		if a.Name == name {
			return a, err
		}
	}
	r.t.Fatalf("no app %s", name)
	return store.App{}, nil
}

func actions(items []Item) map[string]string {
	m := map[string]string{}
	for _, it := range items {
		m[it.Kind+":"+it.Name+"@"+it.Cluster] = it.Action
	}
	return m
}

const shop = `name: shop
services:
  web:
    image: nginx:1.27
    port: 80
secrets:
  API_KEY: super-secret-value
`

func TestExportWritesTheConfigurationWithoutSecretValues(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.app(shop)
	rep, err := r.svc.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Changed || rep.Commit == "" {
		t.Fatalf("export did not commit: %+v", rep)
	}
	dir := t.TempDir()
	run(t, "", "git", "clone", "-q", r.remote, dir)
	b, err := os.ReadFile(filepath.Join(dir, "clusters/prod/apps/shop.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "nginx:1.27") || !strings.Contains(string(b), "API_KEY") {
		t.Errorf("the app file is missing the spec:\n%s", b)
	}
	if strings.Contains(string(b), "super-secret-value") {
		t.Errorf("a secret value reached the repository:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "clusters/prod/cluster.yaml")); err != nil {
		t.Error("no cluster.yaml:", err)
	}

	// Nothing changed, so nothing is committed.
	again, err := r.svc.Export(ctx)
	if err != nil || again.Changed {
		t.Fatalf("an export of the same state committed: %+v %v", again, err)
	}
	// A change is one more commit.
	app, _ := r.st.ListApps(ctx)
	next, _ := spec.Parse([]byte(strings.Replace(shop, "nginx:1.27", "nginx:1.28", 1)))
	if err := r.de.Update(ctx, app[0], next); err != nil {
		t.Fatal(err)
	}
	third, err := r.svc.Export(ctx)
	if err != nil || !third.Changed || third.Commit == rep.Commit {
		t.Fatalf("a changed app was not exported: %+v %v", third, err)
	}
}

// What was exported applies as no change at all.
func TestExportThenPlanIsEmpty(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.app(shop)
	r.app("name: worker\nservices:\n  w:\n    image: busybox\n    command: [sleep, '1000']\nattachments:\n  db:\n    engine: postgres\n    version: '16'\n")
	if _, err := r.svc.Export(ctx); err != nil {
		t.Fatal(err)
	}
	r.switchTo(store.GitSyncSync)
	rep, err := r.svc.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range rep.Items {
		if it.Action != ActionUnchanged {
			t.Errorf("%s %s: %s %s\n%s", it.Kind, it.Name, it.Action, it.Error, it.Diff)
		}
	}
	if len(rep.Items) != 3 {
		t.Errorf("want the cluster and two apps, got %d items", len(rep.Items))
	}
}

func TestApplyChangesWhatTheRepositoryChanges(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.app(shop)
	if _, err := r.svc.Export(ctx); err != nil {
		t.Fatal(err)
	}
	r.switchTo(store.GitSyncSync)

	r.edit("scale up", map[string]string{
		"clusters/prod/apps/shop.yaml": strings.Replace(shop, "port: 80", "port: 80\n    replicas: 3", 1),
		"clusters/prod/apps/blog.yaml": "name: blog\nservices:\n  web:\n    image: ghost:5\n    port: 2368\n",
	})
	plan, err := r.svc.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := actions(plan.Items)
	if got["app:shop@prod"] != ActionUpdate || got["app:blog@prod"] != ActionCreate {
		t.Fatalf("plan: %v", got)
	}
	for _, it := range plan.Items {
		if it.Name == "shop" && !strings.Contains(it.Diff, "+         replicas: 3") {
			t.Errorf("the diff does not show the change:\n%s", it.Diff)
		}
	}
	// A plan changes nothing.
	if apps, _ := r.st.ListApps(ctx); len(apps) != 1 {
		t.Fatalf("plan created an app")
	}

	rep, err := r.svc.Apply(ctx)
	if err != nil {
		for _, it := range rep.Items {
			t.Logf("%s %s %s: %s", it.Kind, it.Name, it.Action, it.Error)
		}
		t.Fatal(err)
	}
	for _, it := range rep.Items {
		if it.changes() && (!it.Applied || it.JobID == 0) {
			t.Errorf("%s was not applied and deployed: %+v", it.Name, it)
		}
	}
	apps, _ := r.st.ListApps(ctx)
	if len(apps) != 2 {
		t.Fatalf("apps after apply: %d", len(apps))
	}
	shopApp, _ := r.byName(ctx, "shop")
	sp, _ := r.de.RawSpec(shopApp)
	if sp.Services["web"].Replicas != 3 {
		t.Errorf("replicas = %d", sp.Services["web"].Replicas)
	}
	if sp.Secrets["API_KEY"] != "super-secret-value" {
		t.Error("applying the repository lost the stored secret value")
	}
	if _, ok := r.svc.Managed(ctx, "shop"); !ok {
		t.Error("shop is not managed after being applied")
	}
	// Applying again is a no-op.
	again, err := r.svc.Apply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := summary(again.Items); n != 0 {
		t.Errorf("a second apply has %d changes", n)
	}
}

func TestOneBadFileAppliesNothing(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.app(shop)
	if _, err := r.svc.Export(ctx); err != nil {
		t.Fatal(err)
	}
	r.switchTo(store.GitSyncSync)
	r.edit("one good, one bad", map[string]string{
		"clusters/prod/apps/shop.yaml":   strings.Replace(shop, "port: 80", "port: 80\n    replicas: 3", 1),
		"clusters/prod/apps/broken.yaml": "name: broken\nservices:\n  web:\n    port: 80\n",
		"clusters/nowhere/apps/x.yaml":   "name: x\nservices:\n  web:\n    image: a\n",
		"clusters/prod/apps/other.yaml":  "name: mismatch\nservices:\n  web:\n    image: a\n",
	})
	rep, err := r.svc.Apply(ctx)
	if err == nil || !strings.Contains(rep.Error, "nothing was applied") {
		t.Fatalf("apply went ahead: %v %+v", err, rep)
	}
	reasons := map[string]string{}
	for _, it := range rep.Items {
		if it.Action == ActionInvalid {
			reasons[it.Path] = it.Error
		}
	}
	if len(reasons) != 3 {
		t.Errorf("invalid items: %v", reasons)
	}
	app, _ := r.byName(ctx, "shop")
	sp, _ := r.de.RawSpec(app)
	if sp.Services["web"].Replicas != 1 {
		t.Error("the good file was applied although another was bad")
	}
	if apps, _ := r.st.ListApps(ctx); len(apps) != 1 {
		t.Errorf("an app was created: %d", len(apps))
	}
}

func TestAppsOutsideTheRepositoryAreLeftAlone(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.app(shop)
	if _, err := r.svc.Export(ctx); err != nil {
		t.Fatal(err)
	}
	r.app("name: scratch\nservices:\n  w:\n    image: busybox\n")
	r.switchTo(store.GitSyncSync)
	rep, err := r.svc.Apply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := actions(rep.Items)["app:scratch@prod"]; got != ActionOrphan {
		t.Errorf("scratch: %q", got)
	}
	if _, ok := r.svc.Managed(ctx, "scratch"); ok {
		t.Error("an app outside the repository is managed")
	}
	if _, ok := r.svc.Managed(ctx, "shop"); !ok {
		t.Error("shop is not managed")
	}
	if apps, _ := r.st.ListApps(ctx); len(apps) != 2 {
		t.Error("an orphan was removed")
	}
}

func TestClusterSettingsFollowTheRepository(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	if _, err := r.svc.Export(ctx); err != nil {
		t.Fatal(err)
	}
	r.switchTo(store.GitSyncSync)
	r.edit("tls and grafana", map[string]string{
		"clusters/prod/cluster.yaml": "addons: [grafana]\ntls:\n  email: ops@example.com\n  staging: true\n",
	})
	if _, err := r.svc.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	c, _ := r.st.Cluster(ctx, r.cid)
	if c.ACMEEmail != "ops@example.com" || !c.ACMEStaging {
		t.Errorf("tls not applied: %+v", c)
	}
	if addons, _ := r.st.ClusterAddons(ctx, r.cid); len(addons) != 1 || addons[0] != "grafana" {
		t.Errorf("addons: %v", addons)
	}
	r.edit("bad addon", map[string]string{"clusters/prod/cluster.yaml": "addons: [nonsense]\n"})
	if rep, err := r.svc.Apply(ctx); err == nil {
		t.Errorf("an unknown add-on was applied: %+v", rep)
	}
}

func TestRepositoryURLs(t *testing.T) {
	for _, u := range []string{"https://github.com/acme/config.git", "http://git.local/x"} {
		if err := checkRepoURL(u, false); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"git@github.com:acme/x.git", "ssh://git@github.com/x", "ext::sh -c id", "file:///etc", "https://user:tok@github.com/x", "", "github.com/x"} {
		if err := checkRepoURL(u, false); err == nil {
			t.Errorf("%q was accepted", u)
		}
	}
}

func TestAnAppSavedButNotDeployedIsDeployedLater(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	if _, err := r.svc.Export(ctx); err != nil {
		t.Fatal(err)
	}
	r.switchTo(store.GitSyncSync)
	// The cluster is not ready, so the app is saved and not deployed.
	if err := r.st.SetPlatformBundle(ctx, r.cid, ""); err != nil {
		t.Fatal(err)
	}
	r.edit("add blog", map[string]string{"clusters/prod/apps/blog.yaml": "name: blog\nservices:\n  web:\n    image: ghost:5\n    port: 2368\n"})
	rep, err := r.svc.Apply(ctx)
	if err == nil {
		t.Fatalf("the deploy cannot have worked: %+v", rep)
	}
	if apps, _ := r.st.ListApps(ctx); len(apps) != 1 {
		t.Fatalf("the app was not saved")
	}
	if err := r.st.SetPlatformBundle(ctx, r.cid, platform.Current.Version); err != nil {
		t.Fatal(err)
	}
	rep, err = r.svc.Apply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var deployed bool
	for _, it := range rep.Items {
		if it.Name == "blog" && it.Action == ActionDeploy && it.JobID != 0 {
			deployed = true
		}
	}
	if !deployed {
		t.Errorf("the saved app was not deployed: %+v", rep.Items)
	}
	// Once deployed it is not deployed again on every run.
	again, err := r.svc.Apply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := summary(again.Items); n != 0 {
		t.Errorf("a later run still has %d changes: %+v", n, again.Items)
	}
}

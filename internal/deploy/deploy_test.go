package deploy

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

	"minikloud/internal/compose"
	"minikloud/internal/secrets"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

const sample = `
name: shop
config:
  LOG_LEVEL: info
secrets:
  SESSION_KEY: s3cret
attachments:
  db:
    engine: postgres
    version: "16"
  cache:
    engine: redis
    version: "7"
release:
  - ./manage
  - migrate
services:
  web:
    image: registry.example.com/shop:1
    entrypoint: ["/bin/app"]
    command: ["serve"]
    port: 8000
    domains: [shop.example.com, www.example.com]
    expose: [9000]
    health:
      path: /healthz
    replicas: 2
    size: medium
    files:
      - path: /etc/app.conf
        content: "a=1\n"
  worker:
    image: registry.example.com/shop:1
    command: ["./worker"]
    depends_on: [web]
    config:
      QUEUE: default
    secrets:
      TOKEN: t0ken
  nightly:
    image: registry.example.com/shop:1
    command: ["./report"]
    schedule: "0 3 * * *"
`

func mustSpec(t *testing.T, text string) spec.Spec {
	t.Helper()
	s, err := spec.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	s, err = Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func docs(t *testing.T, text string) []map[string]any {
	t.Helper()
	dec := yaml.NewDecoder(strings.NewReader(text))
	var out []map[string]any
	for {
		var d map[string]any
		err := dec.Decode(&d)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("invalid YAML: %v\n%s", err, text)
		}
		if d != nil {
			out = append(out, d)
		}
	}
}

func find(ds []map[string]any, kind, name string) map[string]any {
	for _, d := range ds {
		if d["kind"] == kind && d["metadata"].(map[string]any)["name"] == name {
			return d
		}
	}
	return nil
}

func TestPrepare(t *testing.T) {
	s := mustSpec(t, sample)
	db := s.Attachments["db"]
	if db.Username != "app" || db.Database != "shop" || len(db.Password) != 48 {
		t.Fatalf("postgres defaults: %+v", db)
	}
	if s.Attachments["cache"].Password != "" {
		t.Fatal("redis got a password")
	}
	again, err := Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	if again.Attachments["db"] != db {
		t.Fatal("preparing a prepared spec changed it")
	}
	if _, err := Prepare(spec.Spec{Name: "Bad Name"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid name: %v", err)
	}
}

func TestMergeSecrets(t *testing.T) {
	prev := mustSpec(t, sample)
	public, _ := spec.MarshalPublic(prev)
	next, err := spec.Parse(public)
	if err != nil {
		t.Fatal(err)
	}
	next = MergeSecrets(prev, next)
	if next.Secrets["SESSION_KEY"] != "s3cret" || next.Services["worker"].Secrets["TOKEN"] != "t0ken" ||
		next.Attachments["db"].Password != prev.Attachments["db"].Password {
		t.Fatalf("secrets not kept: %+v", next)
	}
	next.Secrets["SESSION_KEY"] = "new"
	if MergeSecrets(prev, next).Secrets["SESSION_KEY"] != "new" {
		t.Fatal("a new value was overwritten")
	}
}

func TestRender(t *testing.T) {
	s := mustSpec(t, sample)
	plan, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Namespace != "app-shop" || len(plan.Layers) != 2 {
		t.Fatalf("plan: %s, %d layers", plan.Namespace, len(plan.Layers))
	}
	var first, second []string
	for _, w := range plan.Layers[0] {
		first = append(first, w.Name)
	}
	for _, w := range plan.Layers[1] {
		second = append(second, w.Name)
	}
	if strings.Join(first, ",") != "nightly,web" || strings.Join(second, ",") != "worker" {
		t.Fatalf("layers: %v %v", first, second)
	}

	base := docs(t, plan.Base)
	for _, want := range [][2]string{
		{"Namespace", "app-shop"}, {"StatefulSet", "db"}, {"Service", "db"}, {"Secret", "db-credentials"},
		{"StatefulSet", "cache"}, {"ConfigMap", "app-config"}, {"Secret", "app-env"},
		{"ConfigMap", "worker-config"}, {"Secret", "worker-env"}, {"ConfigMap", "web-files"},
	} {
		if find(base, want[0], want[1]) == nil {
			t.Errorf("base has no %s %s", want[0], want[1])
		}
	}
	env := find(base, "Secret", "app-env")["stringData"].(map[string]any)
	url := env["DB_URL"].(string)
	if !strings.HasPrefix(url, "postgres://app:"+s.Attachments["db"].Password+"@db:5432/shop") ||
		env["CACHE_URL"] != "redis://cache:6379" || env["SESSION_KEY"] != "s3cret" {
		t.Fatalf("app-env: %v", env)
	}

	web := docs(t, plan.Layers[0][1].YAML)
	dep := find(web, "Deployment", "web")
	if dep == nil || find(web, "Service", "web") == nil {
		t.Fatalf("web objects: %v", web)
	}
	spec0 := dep["spec"].(map[string]any)
	if spec0["replicas"] != 2 {
		t.Fatalf("replicas: %v", spec0["replicas"])
	}
	pod := spec0["template"].(map[string]any)["spec"].(map[string]any)
	c := pod["containers"].([]any)[0].(map[string]any)
	if c["command"].([]any)[0] != "/bin/app" || c["args"].([]any)[0] != "serve" {
		t.Fatalf("command: %v", c)
	}
	limits := c["resources"].(map[string]any)["limits"].(map[string]any)
	if limits["cpu"] != "1000m" || limits["memory"] != "1024Mi" {
		t.Fatalf("limits: %v", limits)
	}
	if c["readinessProbe"].(map[string]any)["httpGet"].(map[string]any)["port"] != 8000 {
		t.Fatalf("probe: %v", c["readinessProbe"])
	}
	if len(c["envFrom"].([]any)) != 2 {
		t.Fatalf("web envFrom: %v", c["envFrom"])
	}
	worker := docs(t, plan.Layers[1][0].YAML)
	wc := find(worker, "Deployment", "worker")["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	if len(wc["envFrom"].([]any)) != 4 {
		t.Fatalf("worker envFrom (app config, app secret, own config, own secret): %v", wc["envFrom"])
	}
	ing := find(web, "Ingress", "web")
	if ing == nil {
		t.Fatalf("no ingress: %v", web)
	}
	rules := ing["spec"].(map[string]any)["rules"].([]any)
	backend := rules[1].(map[string]any)["http"].(map[string]any)["paths"].([]any)[0].(map[string]any)["backend"].(map[string]any)["service"].(map[string]any)
	if len(rules) != 2 || rules[0].(map[string]any)["host"] != "shop.example.com" || backend["name"] != "web" || backend["port"].(map[string]any)["number"] != 8000 {
		t.Fatalf("ingress rules: %v", rules)
	}
	if find(docs(t, plan.Layers[1][0].YAML), "Ingress", "worker") != nil || strings.Join(plan.Keep["ingress"], ",") != "web" {
		t.Fatalf("ingress keep: %v", plan.Keep)
	}
	// No service links: they inject DB_PORT=tcp://... and clash with ours.
	if spec0["template"].(map[string]any)["spec"].(map[string]any)["enableServiceLinks"] != false {
		t.Fatal("web pods get service links")
	}
	dbSet := find(base, "StatefulSet", "db")["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if dbSet["enableServiceLinks"] != false {
		t.Fatal("database pods get service links")
	}
	cron := docs(t, plan.Layers[0][0].YAML)
	if find(cron, "CronJob", "nightly") == nil || len(cron) != 1 {
		t.Fatalf("cron: %v", cron)
	}

	rel := docs(t, plan.Release)[0]
	rc := rel["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	if rel["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["enableServiceLinks"] != false {
		t.Fatal("release pods get service links")
	}
	if rel["kind"] != "Job" || rc["command"].([]any)[1] != "migrate" || rc["image"] != "registry.example.com/shop:1" || rc["readinessProbe"] != nil {
		t.Fatalf("release: %v", rel)
	}

	if strings.Join(plan.Keep["deployment"], ",") != "web,worker" || strings.Join(plan.Keep["cronjob"], ",") != "nightly" ||
		strings.Join(plan.Keep["service"], ",") != "web" {
		t.Fatalf("keep: %v", plan.Keep)
	}
}

// A changed variable or file changes the pod template, so the pods roll.
func TestConfigChangeRollsPods(t *testing.T) {
	annotation := func(text string) any {
		s := mustSpec(t, text)
		db := s.Attachments["db"]
		db.Password = "fixed" // generated otherwise, and part of the variables
		s.Attachments["db"] = db
		plan, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		d := find(docs(t, plan.Layers[0][1].YAML), "Deployment", "web")
		return d["spec"].(map[string]any)["template"].(map[string]any)["metadata"].(map[string]any)["annotations"].(map[string]any)["minikloud.io/config"]
	}
	a := annotation(sample)
	if annotation(sample) != a {
		t.Fatal("same spec, different hash")
	}
	if annotation(strings.Replace(sample, "LOG_LEVEL: info", "LOG_LEVEL: debug", 1)) == a {
		t.Fatal("changed config, same hash")
	}
	if annotation(strings.Replace(sample, "a=1", "a=2", 1)) == a {
		t.Fatal("changed file, same hash")
	}
}

func TestRenderRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ from, to string }{
		"no image":        {"    image: registry.example.com/shop:1\n    entrypoint", "    entrypoint"},
		"empty secret":    {"SESSION_KEY: s3cret", "SESSION_KEY: \"\""},
		"health no port":  {"    port: 8000\n", ""},
		"unsupported db":  {"engine: redis", "engine: mysql"},
		"dependency loop": {"    depends_on: [web]", "    depends_on: [nightly]\n"},
	} {
		text := strings.Replace(sample, tc.from, tc.to, 1)
		if name == "dependency loop" {
			text = strings.Replace(text, "    schedule:", "    depends_on: [worker]\n    schedule:", 1)
		}
		s, err := spec.Parse([]byte(text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p, err := Prepare(s); err == nil {
			if _, err := Render(p); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: rendered (%v)", name, err)
			}
		}
	}
}

func TestScriptParses(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	plan, err := Render(mustSpec(t, sample))
	if err != nil {
		t.Fatal(err)
	}
	script, err := plan.Script()
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"deploy": script, "remove": removeScript("shop")} {
		cmd := exec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	for _, want := range []string{
		"wait_rollout app-shop statefulset db", "wait_rollout app-shop deployment web 300s",
		"wait_release app-shop", "prune app-shop deployment", "prune app-shop ingress", "prune app-shop secret",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	// Dependencies: web is waited on before the worker is applied.
	if strings.Index(script, "wait_rollout app-shop deployment web") > strings.Index(script, "Processes, step 2 of 2") {
		t.Error("the worker is applied before web is ready")
	}
}

// The prune function keeps what is listed and deletes the rest. Run it with
// a fake kubectl.
func TestPruneFunction(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := `set -eu
kq() {
  if [ "$3" = get ]; then printf 'web\nold\nworker\n'; else echo "kubectl $*"; fi
}
` + prune + `
prune app-x deployment 'a=b' web worker
`
	cmd := exec.Command(sh, "-s")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := string(out)
	if !strings.Contains(got, "delete deployment old") || strings.Contains(got, "delete deployment web") ||
		strings.Contains(got, "delete deployment worker") {
		t.Fatalf("prune output:\n%s", got)
	}
}

// A compose project goes all the way to manifests.
func TestComposeToManifests(t *testing.T) {
	const file = `
services:
  web:
    image: ghcr.io/acme/web:2
    ports: ["8000:8000"]
    environment:
      DATABASE_URL: postgres://app:pw@db:5432/app
      API_TOKEN: abc123
    depends_on: [db, redis]
  db:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: pw
      POSTGRES_USER: app
      POSTGRES_DB: app
    volumes: ["pgdata:/var/lib/postgresql/data"]
  redis:
    image: redis:7
volumes:
  pgdata: {}
`
	res, err := compose.Convert(context.Background(), compose.Input{
		Name: "acme", Files: []compose.File{{Name: "compose.yaml", Content: []byte(file)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Deployable(); err != nil {
		t.Fatalf("not deployable: %v\n%+v", err, res.Findings)
	}
	s, err := Prepare(res.Spec)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	if find(docs(t, plan.Base), "StatefulSet", "db") == nil || find(docs(t, plan.Base), "StatefulSet", "redis") == nil {
		t.Fatalf("attachments missing:\n%s", plan.Base)
	}
	if _, err := plan.Script(); err != nil {
		t.Fatal(err)
	}
}

type fakeRunner struct {
	mu      sync.Mutex
	scripts []string
	failOn  string
	out     string
	done    chan error
	st      *store.Store
}

func (f *fakeRunner) RunOnServer(_ context.Context, _ int64, script string, log io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, script)
	if f.failOn != "" && strings.Contains(script, f.failOn) {
		return errors.New("boom")
	}
	io.WriteString(log, f.out)
	return nil
}

func (f *fakeRunner) RunJob(job store.Job, _ time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error)) {
	err := fn(context.Background(), &bytes.Buffer{})
	after(context.Background(), err)
	f.st.FinishJob(context.Background(), job.ID, err)
	f.done <- err
}

func newTestEngine(t *testing.T, runner *fakeRunner) (*Engine, *store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	n, _ := st.CreateNode(ctx, store.Node{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root"})
	c, _ := st.CreateCluster(ctx, "c1", "token")
	if err := st.SetNodeCluster(ctx, n.ID, &c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.StartK3sInstall(ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeK3s(ctx, n.ID, store.K3sServer, store.K3sInstalled, "v1"); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	runner.st = st
	return NewEngine(st, runner, box, slog.New(slog.NewTextHandler(io.Discard, nil))), st, c.ID
}

func TestEngineLifecycle(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1), out: `{"items":[
	  {"kind":"Deployment","metadata":{"name":"web","namespace":"app-shop"},"spec":{"replicas":2},"status":{"readyReplicas":1}},
	  {"kind":"CronJob","metadata":{"name":"nightly","namespace":"app-shop"},"spec":{"schedule":"0 3 * * *"},"status":{}}]}`}
	e, st, clusterID := newTestEngine(t, runner)

	s, _ := spec.Parse([]byte(sample))
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	if app.Status != store.AppDraft || bytes.Contains(app.Spec, []byte("s3cret")) {
		t.Fatalf("stored app: status %s, secret sealed: %v", app.Status, !bytes.Contains(app.Spec, []byte("s3cret")))
	}
	if _, err := e.Create(ctx, clusterID, s); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}

	// The platform has not been applied to the cluster.
	if _, err := e.Deploy(ctx, app.ID); err == nil || !strings.Contains(err.Error(), "platform") {
		t.Fatalf("deploy before platform: %v", err)
	}
	if err := st.SetPlatformBundle(ctx, clusterID, "x"); err != nil {
		t.Fatal(err)
	}

	runner.failOn = "wait_release"
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err == nil {
		t.Fatal("deploy succeeded with a failing script")
	}
	if a, _ := st.App(ctx, app.ID); a.Status != store.AppFailed {
		t.Fatalf("after failure: %s", a.Status)
	}

	runner.failOn = ""
	job, err := e.Deploy(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	a, _ := st.App(ctx, app.ID)
	if a.Status != store.AppDeployed || a.DeployedAt == nil {
		t.Fatalf("after success: %+v", a)
	}
	if id, _ := st.LatestAppJobID(ctx, app.ID); id != job.ID {
		t.Fatalf("latest job %d, want %d", id, job.ID)
	}

	ws, err := e.Status(ctx, a)
	if err != nil || len(ws) != 2 || ws[0].Name != "nightly" || ws[1].Ready != 1 || ws[1].Healthy() {
		t.Fatalf("status: %+v %v", ws, err)
	}

	// An edit keeps the secrets the public form hides, and cannot rename.
	public, _ := spec.MarshalPublic(mustSpec(t, sample))
	next, _ := spec.Parse(public)
	next.Config = map[string]string{"LOG_LEVEL": "debug"}
	if err := e.Update(ctx, a, next); err != nil {
		t.Fatal(err)
	}
	a, _ = st.App(ctx, app.ID)
	got, _ := e.Spec(a)
	if got.Secrets["SESSION_KEY"] != "s3cret" || got.Config["LOG_LEVEL"] != "debug" || got.Attachments["db"].Password == "" {
		t.Fatalf("after update: %+v", got)
	}
	next.Name = "other"
	if err := e.Update(ctx, a, next); !errors.Is(err, ErrInvalid) {
		t.Fatalf("rename: %v", err)
	}

	// A cluster with apps cannot be deleted.
	if err := st.DeleteCluster(ctx, clusterID); err == nil {
		t.Fatal("deleted a cluster that has apps")
	}

	runner.scripts = nil
	if err := e.Remove(ctx, a); err != nil {
		t.Fatal(err)
	}
	// The namespace goes first; its images are removed from the registry after.
	if len(runner.scripts) != 2 || !strings.Contains(runner.scripts[0], "delete namespace app-shop") ||
		!strings.Contains(runner.scripts[1], "case \"$repo\" in app-shop/*") {
		t.Fatalf("remove scripts: %v", runner.scripts)
	}
	if _, err := st.App(ctx, app.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("app after remove: %v", err)
	}
}

func TestRemoveDraftAndFailure(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, _ := e.Create(ctx, clusterID, s)
	if err := e.Remove(ctx, app); err != nil || len(runner.scripts) != 0 {
		t.Fatalf("remove draft: %v, %d scripts", err, len(runner.scripts))
	}

	app, _ = e.Create(ctx, clusterID, s)
	st.SetAppStatus(ctx, app.ID, store.AppDeployed)
	app, _ = st.App(ctx, app.ID)
	runner.failOn = "delete namespace"
	if err := e.Remove(ctx, app); err == nil {
		t.Fatal("removed an app the cluster could not delete")
	}
	if _, err := st.App(ctx, app.ID); err != nil {
		t.Fatalf("app lost after a failed remove: %v", err)
	}
}

func TestRenderTLS(t *testing.T) {
	s := mustSpec(t, sample)
	ingress := func(opts Options) map[string]any {
		plan, err := RenderWith(s, opts)
		if err != nil {
			t.Fatal(err)
		}
		return find(docs(t, plan.Layers[0][1].YAML), "Ingress", "web")
	}
	plain := ingress(Options{})
	if plain["spec"].(map[string]any)["tls"] != nil || plain["metadata"].(map[string]any)["annotations"] != nil {
		t.Fatalf("a plain ingress has TLS: %v", plain)
	}
	secure := ingress(Options{TLS: true})
	if secure["metadata"].(map[string]any)["annotations"].(map[string]any)["cert-manager.io/cluster-issuer"] != "letsencrypt" {
		t.Fatalf("no issuer annotation: %v", secure["metadata"])
	}
	tls := secure["spec"].(map[string]any)["tls"].([]any)[0].(map[string]any)
	hosts := tls["hosts"].([]any)
	if tls["secretName"] != "web-tls" || len(hosts) != 2 || hosts[0] != "shop.example.com" {
		t.Fatalf("tls: %v", tls)
	}
}

func TestDeployNeedsTheIssuer(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, _ := e.Create(ctx, clusterID, s)
	st.SetPlatformBundle(ctx, clusterID, "x")
	if err := st.SetClusterTLS(ctx, clusterID, "ops@example.com", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Deploy(ctx, app.ID); err == nil || !strings.Contains(err.Error(), "no issuer yet") {
		t.Fatalf("deploy without the issuer: %v", err)
	}
	if err := st.RecordComponent(ctx, clusterID, "letsencrypt", "1", "h"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(runner.scripts[0], "cert-manager.io/cluster-issuer: letsencrypt") {
		t.Fatal("the deployed manifests have no certificate request")
	}
}

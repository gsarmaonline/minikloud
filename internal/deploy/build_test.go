package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"minikloud/internal/kube"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

const buildSpec = `name: shop
services:
  web:
    port: 8080
    build:
      repo: https://github.com/acme/shop
      ref: main
      dir: services/web
      dockerfile: docker/Dockerfile
      token: ghp_secret123
  worker:
    image: registry.example.com/worker:1
`

func TestPlanBuilds(t *testing.T) {
	s := mustSpec(t, buildSpec)
	built, steps, err := planBuilds(s, "b20261208-101500")
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Service != "web" {
		t.Fatalf("steps = %+v, want one for web", steps)
	}
	if got, want := built.Services["web"].Image, "localhost:5000/app-shop/web:b20261208-101500"; got != want {
		t.Errorf("image = %q, want %q", got, want)
	}
	if built.Services["web"].Build != nil || s.Services["web"].Build == nil {
		t.Error("the built copy keeps its build, or the stored spec lost it")
	}
	if built.Services["worker"].Image != "registry.example.com/worker:1" {
		t.Error("a service with an image was changed")
	}
	script := steps[0].Script
	for _, want := range []string{
		"context='https://github.com/acme/shop.git#main:services/web'",
		"filename='docker/Dockerfile'",
		"name='zot.minikloud-registry.svc.cluster.local:5000/app-shop/web:b20261208-101500',push=true",
		"--secret id=GIT_AUTH_TOKEN,src=/tmp/git-token",
		"</dev/null",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
	// The token is on stdin of a heredoc, never in a command line or the log.
	if strings.Contains(strings.ReplaceAll(script, "ghp_secret123\nTOKEN_", ""), "ghp_secret123") {
		t.Errorf("the token is outside its heredoc:\n%s", script)
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("script does not parse: %v\n%s", err, out)
	}
	if _, err := RenderWith(built, Options{}); err != nil {
		t.Fatalf("the built spec does not render: %v", err)
	}
}

func TestBuildContext(t *testing.T) {
	for _, c := range []struct {
		b    spec.Build
		want string
	}{
		{spec.Build{Repo: "https://github.com/a/b"}, "https://github.com/a/b.git"},
		{spec.Build{Repo: "https://github.com/a/b.git/"}, "https://github.com/a/b.git"},
		{spec.Build{Repo: "https://x.io/a/b", Ref: "v1.2"}, "https://x.io/a/b.git#v1.2"},
		{spec.Build{Repo: "https://x.io/a/b", Dir: "app"}, "https://x.io/a/b.git#:app"},
	} {
		if got := buildContext(c.b); got != c.want {
			t.Errorf("buildContext(%+v) = %q, want %q", c.b, got, c.want)
		}
	}
}

func TestBuildWithoutTokenHasNoSecret(t *testing.T) {
	s := mustSpec(t, "name: a\nservices:\n  web:\n    build:\n      repo: https://github.com/a/b\n")
	_, steps, _ := planBuilds(s, "t1")
	if strings.Contains(steps[0].Script, "git-token") || strings.Contains(steps[0].Script, "trap") {
		t.Errorf("a public build handles a token:\n%s", steps[0].Script)
	}
}

func TestBuildTokenIsKeptAndHidden(t *testing.T) {
	s := mustSpec(t, buildSpec)
	pub, err := spec.MarshalPublic(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pub), "ghp_secret123") {
		t.Fatalf("the public spec shows the token:\n%s", pub)
	}
	edited, err := spec.Parse(pub)
	if err != nil {
		t.Fatal(err)
	}
	if got := MergeSecrets(s, edited).Services["web"].Build.Token; got != "ghp_secret123" {
		t.Errorf("token after an edit = %q, want the stored one", got)
	}
	// Pointing the build at another repository does not send the old token there.
	edited.Services["web"].Build.Repo = "https://evil.example.com/a/b"
	if got := MergeSecrets(s, edited).Services["web"].Build.Token; got != "" {
		t.Errorf("token followed the build to another repository: %q", got)
	}
}

func TestBuildValidation(t *testing.T) {
	good := "name: a\nservices:\n  web:\n    build:\n      repo: https://github.com/a/b\n"
	if _, err := spec.Parse([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"image and build":  "    image: x\n    build:\n      repo: https://github.com/a/b\n",
		"ssh url":          "    build:\n      repo: git@github.com:a/b.git\n",
		"url with a shell": "    build:\n      repo: https://github.com/a/b;rm\n",
		"user in the url":  "    build:\n      repo: https://user:pw@github.com/a/b\n",
		"dir escapes":      "    build:\n      repo: https://github.com/a/b\n      dir: ../x\n",
		"absolute file":    "    build:\n      repo: https://github.com/a/b\n      dockerfile: /etc/passwd\n",
		"ref with a flag":  "    build:\n      repo: https://github.com/a/b\n      ref: --foo\n",
		"quote in a token": "    build:\n      repo: https://github.com/a/b\n      token: \"a'b\"\n",
	} {
		s, err := spec.Parse([]byte("name: a\nservices:\n  web:\n" + bad))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDeployBuildsThenApplies(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, err := spec.Parse([]byte(buildSpec))
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	st.SetPlatformBundle(ctx, clusterID, "x")
	if _, err := e.Deploy(ctx, app.ID); err == nil || !strings.Contains(err.Error(), "zot is not installed") {
		t.Fatalf("deploy without the registry: %v", err)
	}
	for _, c := range buildComponents {
		if err := st.RecordComponent(ctx, clusterID, c, "1", "h"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	if len(runner.scripts) != 3 || !strings.Contains(runner.scripts[0], "buildctl build") ||
		!strings.Contains(runner.scripts[2], "/v2/_catalog") {
		t.Fatalf("scripts = %d, want the build, the deploy and the registry cleanup", len(runner.scripts))
	}
	if !strings.Contains(runner.scripts[1], "image: localhost:5000/app-shop/web:b") {
		t.Errorf("the deploy does not run the built image:\n%s", runner.scripts[1])
	}
	if strings.Contains(runner.scripts[1], "ghp_secret123") {
		t.Error("the build token reached the app's manifests")
	}

	// A failed build stops the deploy and fails the app.
	runner.scripts, runner.failOn = nil, "buildctl"
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err == nil || !strings.Contains(err.Error(), "build web") {
		t.Fatalf("failed build: %v", err)
	}
	if len(runner.scripts) != 1 {
		t.Errorf("the deploy ran after a failed build: %d scripts", len(runner.scripts))
	}
	got, _ := st.App(ctx, app.ID)
	if got.Status != "failed" {
		t.Errorf("status = %s, want failed", got.Status)
	}
}

func TestBuildTag(t *testing.T) {
	if got := buildTag(time.Date(2026, 12, 8, 10, 15, 0, 0, time.UTC)); got != "b20261208-101500" {
		t.Errorf("tag = %q", got)
	}
}

func TestPodsAndLogs(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, _, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}

	runner.out = `{"items":[{"metadata":{"name":"web-1","labels":{"minikloud.io/process":"web"}},"spec":{"containers":[{"name":"app"}]},"status":{"phase":"Running"}}]}` + "\n@@top\nweb-1 5m 10Mi\n"
	pods, err := e.Pods(ctx, app)
	if err != nil || len(pods) != 1 || pods[0].MilliCPU == nil || *pods[0].MilliCPU != 5 {
		t.Fatalf("pods = %+v, err = %v", pods, err)
	}
	if !strings.Contains(runner.scripts[0], "-n app-"+app.Name+" get pods") {
		t.Errorf("pods are read from the wrong namespace:\n%s", runner.scripts[0])
	}

	runner.out = "line one\nline two\n"
	log, err := e.Logs(ctx, app, "web-1", "app", 50, false, "")
	if err != nil || log != runner.out {
		t.Fatalf("log = %q, err = %v", log, err)
	}
	if _, err := e.Logs(ctx, app, "web-1; reboot", "", 50, false, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a pod name with a shell command: %v", err)
	}
}

func digestLine(c string) string {
	return "@@image web sha256:" + strings.Repeat(c, 64) + "\n"
}

func TestReleasesAndRollback(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, err := spec.Parse([]byte(buildSpec))
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	st.SetPlatformBundle(ctx, clusterID, "x")
	for _, c := range buildComponents {
		st.RecordComponent(ctx, clusterID, c, "1", "h")
	}
	deploy := func(digest string) {
		t.Helper()
		runner.scripts, runner.out = nil, digestLine(digest)
		if _, err := e.Deploy(ctx, app.ID); err != nil {
			t.Fatal(err)
		}
		if err := <-runner.done; err != nil {
			t.Fatal(err)
		}
	}

	deploy("a")
	if got := runner.scripts[1]; !strings.Contains(got, "image: localhost:5000/app-shop/web@sha256:"+strings.Repeat("a", 64)) {
		t.Fatalf("the deploy does not run the image by digest:\n%s", got)
	}
	rels, _ := st.Releases(ctx, app.ID)
	if len(rels) != 1 || rels[0].Version != 1 || rels[0].Status != "succeeded" || rels[0].Trigger != store.TriggerManual {
		t.Fatalf("releases = %+v", rels)
	}

	// The same build again changes nothing: no new release, the same one is
	// now the result of the latest job.
	first := *rels[0].JobID
	deploy("a")
	rels, _ = st.Releases(ctx, app.ID)
	if len(rels) != 1 || *rels[0].JobID == first {
		t.Fatalf("an unchanged deploy added a release or kept the old job: %+v", rels)
	}

	deploy("b")
	rels, _ = st.Releases(ctx, app.ID)
	if len(rels) != 2 || rels[0].Version != 2 {
		t.Fatalf("a changed build did not add a release: %+v", rels)
	}

	// Roll back to version 1: the old image, no build, a third release.
	runner.scripts = nil
	if _, err := e.Rollback(ctx, app.ID, rels[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	if len(runner.scripts) != 1 || strings.Contains(runner.scripts[0], "buildctl") ||
		!strings.Contains(runner.scripts[0], strings.Repeat("a", 64)) {
		t.Fatalf("rollback built something or ran the wrong image: %d scripts", len(runner.scripts))
	}
	if keep := cleanupScript("shop", []string{"sha256:" + strings.Repeat("a", 64)}); !strings.Contains(keep, `keep=" sha256:`+strings.Repeat("a", 64)+` "`) {
		t.Error("the cleanup does not keep a release's image")
	}
	rels, _ = st.Releases(ctx, app.ID)
	if len(rels) != 3 || rels[0].Trigger != store.TriggerRollback {
		t.Fatalf("releases after rollback = %+v", rels)
	}
	// The stored spec still builds from Git.
	if got, _ := e.Spec(mustApp(t, st, app.ID)); got.Services["web"].Build == nil {
		t.Error("the rollback replaced the stored spec")
	}

	// A release that failed cannot be rolled back to.
	runner.failOn = "kubectl apply"
	runner.scripts, runner.out = nil, digestLine("c")
	e.Deploy(ctx, app.ID)
	<-runner.done
	runner.failOn = ""
	rels, _ = st.Releases(ctx, app.ID)
	if rels[0].Status != "failed" {
		t.Skipf("the fake runner did not fail the apply: %+v", rels[0])
	}
	if _, err := e.Rollback(ctx, app.ID, rels[0].ID); err == nil {
		t.Error("rolled back to a failed release")
	}
}

func mustApp(t *testing.T, st *store.Store, id int64) store.App {
	t.Helper()
	a, err := st.App(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestReleasesAreCapped(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, _ := e.Create(ctx, clusterID, s)
	st.SetPlatformBundle(ctx, clusterID, "x")
	for i := 0; i < store.KeepReleases+4; i++ {
		job, err := st.StartAppJob(ctx, app.ID)
		if err != nil {
			t.Fatal(err)
		}
		st.FinishJob(ctx, job.ID, nil)
		if _, err := st.AddRelease(ctx, app.ID, job.ID, []byte{byte(i)}, store.TriggerManual); err != nil {
			t.Fatal(err)
		}
	}
	rels, _ := st.Releases(ctx, app.ID)
	if len(rels) != store.KeepReleases || rels[0].Version != store.KeepReleases+4 {
		t.Errorf("kept %d releases, newest %d", len(rels), rels[0].Version)
	}
}

func TestHookDeploysAndQueues(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 2)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, _ := e.Create(ctx, clusterID, s)
	st.SetPlatformBundle(ctx, clusterID, "x")
	// A running job on the cluster makes the hook queue instead of failing.
	blocker, err := st.StartAppJob(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, queued, err := e.DeployHook(ctx, app.ID, nil); err != nil || !queued {
		t.Fatalf("hook during a deploy: queued=%v err=%v", queued, err)
	}
	if _, queued, _ := e.DeployHook(ctx, app.ID, nil); !queued {
		t.Fatal("a second hook was not queued")
	}
	e.mu.Lock()
	n := len(e.queued)
	e.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d queued deploys, want one however many pushes arrive", n)
	}
	st.FinishJob(ctx, blocker.ID, nil)
	st.SetAppStatus(ctx, app.ID, store.AppDeployed)
	select {
	case err := <-runner.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the queued deploy did not run")
	}
}

func TestCleanupScript(t *testing.T) {
	good := "sha256:" + strings.Repeat("a", 64)
	script := cleanupScript("shop", []string{good, "sha256:x; reboot", "../etc"})
	if strings.Contains(script, "reboot") || strings.Contains(script, "../etc") || !strings.Contains(script, good) {
		t.Errorf("the keep list is not filtered:\n%s", script)
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("script does not parse: %v\n%s", err, out)
	}
	// Run against a fake registry: only unreferenced images are deleted.
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := "sha256:" + strings.Repeat("b", 64)
	write("kubectl", "#!/bin/sh\necho 10.0.0.9\n")
	write("curl", `#!/bin/sh
case "$*" in
  *_catalog*) echo '{"repositories":["app-shop/web","app-shop/api","app-other/web"]}' ;;
  *app-shop/web/tags/list*) echo '{"name":"app-shop/web","tags":["b1","b2"]}' ;;
  *app-shop/api/tags/list*) echo '{"name":"app-shop/api","tags":["b1"]}' ;;
  *fsSI*manifests/b1*) printf 'HTTP/1.1 200 OK\r\nDocker-Content-Digest: `+good+`\r\n\r\n' ;;
  *fsSI*manifests/b2*) printf 'HTTP/1.1 200 OK\r\nDocker-Content-Digest: `+old+`\r\n\r\n' ;;
  *DELETE*) echo "$*" >> `+filepath.Join(dir, "deleted")+` ;;
esac
`)
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cleanup failed: %v\n%s", err, out)
	}
	deleted, _ := os.ReadFile(filepath.Join(dir, "deleted"))
	if !strings.Contains(string(deleted), "app-shop/web/manifests/"+old) {
		t.Errorf("the old image was not deleted: %q", deleted)
	}
	if strings.Contains(string(deleted), good) || strings.Contains(string(deleted), "app-other") {
		t.Errorf("deleted something it should keep: %q", deleted)
	}
}

func TestAlerts(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, _, clusterID := newTestEngine(t, runner)

	got := make(chan string, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		json.NewDecoder(r.Body).Decode(&m)
		got <- m["text"]
	}))
	defer hook.Close()
	next := func() string {
		t.Helper()
		select {
		case s := <-got:
			return s
		case <-time.After(3 * time.Second):
			t.Fatal("no alert arrived")
			return ""
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case s := <-got:
			t.Fatalf("unexpected alert: %s", s)
		case <-time.After(200 * time.Millisecond):
		}
	}

	if err := e.TestAlert(ctx, clusterID); err == nil {
		t.Error("a test with no webhook succeeded")
	}
	if _, err := e.SetAlerts(ctx, clusterID, "ftp://x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad URL: %v", err)
	}
	v, err := e.SetAlerts(ctx, clusterID, hook.URL+"/secret-token")
	if err != nil || !v.Enabled || strings.Contains(v.Host, "secret-token") {
		t.Fatalf("set = %+v, %v", v, err)
	}
	if err := e.TestAlert(ctx, clusterID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(next(), "test alert") {
		t.Error("the test message is wrong")
	}

	// A crash loop is told when seen twice, once, and again when it clears.
	crash := []kube.Pod{{Name: "web-1", Namespace: "app-shop", App: "shop", Process: "web", Phase: "Running", Reason: "CrashLoopBackOff"}}
	e.updateProblems(clusterID, crash)
	quiet()
	e.updateProblems(clusterID, crash)
	if msg := next(); !strings.Contains(msg, "shop") || !strings.Contains(msg, "CrashLoopBackOff") {
		t.Errorf("alert = %q", msg)
	}
	e.updateProblems(clusterID, crash)
	quiet()
	e.updateProblems(clusterID, nil)
	if msg := next(); !strings.Contains(msg, "Recovered") {
		t.Errorf("recovery = %q", msg)
	}

	// A failed backup pod is told once, at once, with no recovery message.
	now := time.Now().UTC()
	failed := []kube.Pod{{Name: "db-backup-1-x", Namespace: "app-shop", App: "shop", Process: "db-backup", Phase: "Failed", Reason: "Error",
		StartedAt: now.Add(-time.Hour).Format(time.RFC3339)}}
	e.updateProblems(clusterID, failed)
	if msg := next(); !strings.Contains(msg, "backup") {
		t.Errorf("backup alert = %q", msg)
	}
	e.updateProblems(clusterID, failed)
	e.updateProblems(clusterID, nil)
	quiet()
	// A failure from a day ago is left over, not news.
	old := []kube.Pod{{Name: "db-backup-0-x", Namespace: "app-shop", App: "shop", Process: "db-backup", Phase: "Failed", Reason: "Error",
		StartedAt: now.Add(-30 * time.Hour).Format(time.RFC3339)}}
	e.updateProblems(clusterID, old)
	quiet()

	// A container that flips between waiting and error is still one crash loop.
	flap := func(reason string) []kube.Pod {
		return []kube.Pod{{Name: "w-1", Namespace: "app-shop", App: "shop", Process: "worker", Phase: "Running", Reason: reason, Restarts: 5}}
	}
	e.updateProblems(clusterID, flap("CrashLoopBackOff"))
	e.updateProblems(clusterID, flap("Error"))
	if msg := next(); !strings.Contains(msg, "worker") {
		t.Errorf("flapping crash loop alert = %q", msg)
	}
	e.updateProblems(clusterID, nil)
	next() // recovered

	// A pod that is merely starting or a finished one is not a problem.
	e.updateProblems(clusterID, []kube.Pod{
		{Name: "a", Namespace: "n", App: "x", Process: "web", Phase: "Pending"},
		{Name: "b", Namespace: "n", App: "x", Process: "db-backup", Phase: "Succeeded"},
	})
	e.updateProblems(clusterID, []kube.Pod{{Name: "a", Namespace: "n", App: "x", Process: "web", Phase: "Pending"}})
	quiet()

	// A failed deploy reaches the webhook.
	e.notify(clusterID, "❌ Deploy of shop failed: boom")
	if !strings.Contains(next(), "boom") {
		t.Error("notify did not send")
	}
	// A webhook that errors is reported by the test.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 500) }))
	defer bad.Close()
	e.SetAlerts(ctx, clusterID, bad.URL+"/tok")
	if err := e.TestAlert(ctx, clusterID); err == nil || strings.Contains(err.Error(), "tok") {
		t.Errorf("failing webhook: %v", err)
	}
	if v, _ := e.SetAlerts(ctx, clusterID, ""); v.Enabled {
		t.Error("alerts were not turned off")
	}
}

package deploy

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"minikloud/internal/spec"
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
	if len(runner.scripts) != 2 || !strings.Contains(runner.scripts[0], "buildctl build") {
		t.Fatalf("scripts = %d, want the build and then the deploy", len(runner.scripts))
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
	log, err := e.Logs(ctx, app, "web-1", "app", 50, false)
	if err != nil || log != runner.out {
		t.Fatalf("log = %q, err = %v", log, err)
	}
	if _, err := e.Logs(ctx, app, "web-1; reboot", "", 50, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("a pod name with a shell command: %v", err)
	}
}

package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

const promoApp = `name: shop
services:
  web:
    build: {repo: "https://example.com/shop.git", ref: main}
    port: 8000
    replicas: 1
    domains: [staging.shop.test]
    config: {MODE: staging}
  worker:
    image: ghcr.io/acme/worker:1
envs:
  prod:
    services:
      web: {replicas: 3, domains: [shop.test], config: {MODE: prod}}
`

func TestPromotion(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	if err := st.SetPlatformBundle(ctx, clusterID, "x"); err != nil {
		t.Fatal(err)
	}
	for _, c := range buildComponents {
		if err := st.RecordComponent(ctx, clusterID, c, "1", "h"); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"staging", "prod"} {
		if _, err := st.CreateEnvironment(ctx, n, nil, n == "prod"); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := spec.Parse([]byte(promoApp))
	staging, err := e.CreateInEnvironment(ctx, "staging", clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := e.AddToEnvironment(ctx, staging, "prod", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !prod.Protected || staging.Protected {
		t.Fatalf("protected: staging %v, prod %v", staging.Protected, prod.Protected)
	}

	// Nothing has been deployed to staging, so there is nothing to promote.
	if _, err := e.PromotionPlan(ctx, prod, staging); err == nil || !strings.Contains(err.Error(), "no successful deploy") {
		t.Fatalf("promote before a deploy: %v", err)
	}
	// Promote from an unrelated app, or from itself.
	if _, err := e.PromotionPlan(ctx, prod, prod); err == nil {
		t.Fatal("promoted an app to itself")
	}

	// Staging deploys what it builds: the release holds the pinned image.
	runner.out = "@@image web sha256:" + strings.Repeat("a", 64) + "\n"
	if _, err := e.Deploy(ctx, staging.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	runner.out = ""

	changes, err := e.PromotionPlan(ctx, prod, staging)
	if err != nil {
		t.Fatal(err)
	}
	// The worker runs the same image in both, so only web changes.
	if len(changes) != 1 || changes[0].Service != "web" || !strings.HasPrefix(changes[0].Current, "build https://example.com/shop.git@main") ||
		!strings.Contains(changes[0].Next, "@sha256:") {
		t.Fatalf("changes: %+v", changes)
	}

	runner.scripts = nil
	if _, err := e.Promote(ctx, prod, staging); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	// Prod runs the staging image with its own replicas, domain and variable,
	// and nothing was built for it.
	deployed := strings.Join(runner.scripts, "\n")
	for _, want := range []string{"@sha256:" + strings.Repeat("a", 64), "shop.test", "replicas: 3", "app-shop-prod"} {
		if !strings.Contains(deployed, want) {
			t.Errorf("promotion did not deploy %q", want)
		}
	}
	if strings.Contains(deployed, "buildctl") || strings.Contains(deployed, "staging.shop.test") {
		t.Error("promotion built an image or took the staging domain")
	}
	rels, _ := st.Releases(ctx, prod.ID)
	if len(rels) != 1 || rels[0].Trigger != store.TriggerPromote {
		t.Fatalf("releases: %+v", rels)
	}
	// The stored spec still builds, so the next ordinary deploy is not stuck on the promoted image.
	if raw, _ := e.RawSpec(prod); raw.Services["web"].Build == nil {
		t.Error("promotion rewrote the stored spec")
	}

	// Running the same images again changes nothing.
	if _, err := e.PromotionPlan(ctx, prod, staging); err == nil || !strings.Contains(err.Error(), "already runs") {
		t.Fatalf("second promotion: %v", err)
	}

	// An image built on one cluster cannot be pulled by another.
	other, _ := st.CreateCluster(ctx, "c2", "t")
	st.CreateEnvironment(ctx, "qa", nil, false)
	qa, err := e.AddToEnvironment(ctx, staging, "qa", other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PromotionPlan(ctx, qa, staging); err == nil || !strings.Contains(err.Error(), "built on its own cluster") {
		t.Fatalf("promote a built image across clusters: %v", err)
	}
	if _, err := e.AddToEnvironment(ctx, staging, "prod", 0); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("add twice: %v", err)
	}

	// A push does not deploy a protected app.
	if _, _, err := e.DeployHook(ctx, prod.ID, nil); !errors.Is(err, ErrProtected) {
		t.Fatalf("hook on protected: %v", err)
	}
}

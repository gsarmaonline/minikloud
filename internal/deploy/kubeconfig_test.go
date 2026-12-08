package deploy

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

func TestOptionsForClusterKinds(t *testing.T) {
	if o := OptionsFor(store.Cluster{Kind: store.KindK3s}); o.TLS {
		t.Errorf("a k3s cluster with no contact email has TLS: %+v", o)
	}
	if o := OptionsFor(store.Cluster{Kind: store.KindK3s, ACMEEmail: "a@b.co"}); !o.TLS || o.Issuer != "" {
		t.Errorf("k3s: %+v", o)
	}
	if o := OptionsFor(store.Cluster{Kind: store.KindKubeconfig, ACMEEmail: "ignored@b.co"}); o.TLS {
		t.Errorf("a kubeconfig cluster used the contact email: %+v", o)
	}
	o := OptionsFor(store.Cluster{Kind: store.KindKubeconfig, Issuer: "corp-issuer"})
	if !o.TLS || o.Issuer != "corp-issuer" {
		t.Fatalf("kubeconfig: %+v", o)
	}

	s, err := spec.Parse([]byte("name: shop\nservices:\n  web:\n    image: nginx\n    port: 80\n    domains: [shop.example.com]\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := RenderWith(s, o)
	if err != nil {
		t.Fatal(err)
	}
	var ing map[string]any
	for _, layer := range plan.Layers {
		for _, w := range layer {
			if d := find(docs(t, w.YAML), "Ingress", "web"); d != nil {
				ing = d
			}
		}
	}
	if ing == nil || !strings.Contains(fmt.Sprint(ing["metadata"]), "cert-manager.io/cluster-issuer:corp-issuer") {
		t.Fatalf("the ingress does not name the cluster's issuer:\n%v", ing)
	}
}

func TestKubeconfigClusterRefusesBuildsButDeploysImages(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, _ := newTestEngine(t, runner)
	c, err := st.CreateKubeconfigCluster(ctx, "eks", "sealed")
	if err != nil {
		t.Fatal(err)
	}

	built, _ := spec.Parse([]byte(buildSpec))
	app, err := e.Create(ctx, c.ID, built)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Deploy(ctx, app.ID); err == nil || !strings.Contains(err.Error(), "use an image from a registry") {
		t.Fatalf("a build on a kubeconfig cluster: %v", err)
	}

	// TLS there never waits for the issuer minikloud installs on its own
	// clusters: the cluster brings its own.
	if err := st.SetClusterIssuer(ctx, c.ID, "corp-issuer"); err != nil {
		t.Fatal(err)
	}
	img, _ := spec.Parse([]byte("name: plain\nservices:\n  web:\n    image: nginx\n    port: 80\n    domains: [plain.example.com]\n"))
	app, err = e.Create(ctx, c.ID, img)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatalf("an image app on a kubeconfig cluster: %v", err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
}

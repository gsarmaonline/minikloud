package deploy

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"minikloud/internal/spec"
)

type fakeSecrets map[string]string

func (f fakeSecrets) Resolve(_ context.Context, ref string) (string, error) {
	if v, ok := f[ref]; ok {
		return v, nil
	}
	return "", fmt.Errorf("the secret %s is not in the builtin secret store", strings.TrimPrefix(ref, "secret://"))
}

const withRefs = `name: shop
secrets:
  DB_PASSWORD: secret://prod/db
  PLAIN: just-a-value
services:
  web:
    image: nginx
    port: 80
    secrets:
      API_KEY: secret://prod/api#key
`

func TestSecretReferencesAreReadWhenDeploying(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	st.SetPlatformBundle(ctx, clusterID, "x")
	e.WithSecrets(fakeSecrets{"secret://prod/db": "from-the-store", "secret://prod/api#key": "api-key-value"})

	s, err := spec.Parse([]byte(withRefs))
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	script := strings.Join(runner.scripts, "\n")
	for _, want := range []string{"from-the-store", "api-key-value", "just-a-value"} {
		if !strings.Contains(script, want) {
			t.Errorf("%q is not in what was deployed", want)
		}
	}
	if strings.Contains(script, "secret://") {
		t.Error("a reference reached the cluster")
	}
	// The stored spec keeps the references, not the values.
	raw, _ := st.App(ctx, app.ID)
	if strings.Contains(string(raw.Spec), "from-the-store") {
		t.Error("a value from the store was written into the app's spec")
	}

	// A secret that is not there stops the deploy, and names it.
	e.WithSecrets(fakeSecrets{})
	runner.scripts = nil
	if _, err := e.Deploy(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err == nil || !strings.Contains(err.Error(), "DB_PASSWORD") || !strings.Contains(err.Error(), "prod/db") {
		t.Fatalf("a missing secret was not reported: %v", err)
	}
	if len(runner.scripts) != 0 {
		t.Error("something was deployed without its secret")
	}
}

func TestMalformedSecretReferenceIsRefusedWhenSaving(t *testing.T) {
	s, err := spec.Parse([]byte("name: a\nsecrets:\n  X: secret://a//b\nservices:\n  w: {image: nginx, port: 80}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Validate(); err == nil || !strings.Contains(err.Error(), "valid secret name") {
		t.Fatalf("%v", err)
	}
}

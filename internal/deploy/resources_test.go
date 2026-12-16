package deploy

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"minikloud/internal/resource"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

type fakeResources struct {
	mu        sync.Mutex
	applied   []string
	allowed   []bool
	hosts     [][]string
	destroyed []string
	fail      error
	outputs   map[string]resource.Value
}

func (f *fakeResources) Apply(_ context.Context, app, name string, r spec.Resource, hosts []string, allow bool, log io.Writer) (resource.Applied, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, app+"/"+name)
	f.allowed = append(f.allowed, allow)
	f.hosts = append(f.hosts, hosts)
	if f.fail != nil {
		return resource.Applied{}, f.fail
	}
	return resource.Applied{Module: "aws/s3-bucket", Account: r.Account, Outputs: f.outputs}, nil
}
func (f *fakeResources) Check(context.Context, string, string, spec.Resource, []string) ([]string, error) {
	return []string{"terraform: aws_s3_bucket.this has been deleted"}, nil
}
func (f *fakeResources) Destroy(_ context.Context, rec store.AppResource, _ []string, _ io.Writer) error {
	f.destroyed = append(f.destroyed, rec.App+"/"+rec.Name)
	return nil
}
func (f *fakeResources) Export(context.Context, store.AppResource, []string, string) (map[string]string, error) {
	return map[string]string{"main.tf": "x"}, nil
}

const withResources = `name: shop
services:
  web:
    image: nginx
    port: 80
resources:
  uploads:
    kind: bucket
    account: aws-prod
    vars: {region: eu-west-1}
    expose: {BUCKET: bucket, AWS_SECRET_ACCESS_KEY: secret_key}
`

func TestResourcesAreAppliedBeforeTheAppAndTheirOutputsReachIt(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	st.SetPlatformBundle(ctx, clusterID, "x")
	fr := &fakeResources{outputs: map[string]resource.Value{
		"bucket":     {Value: "shop-uploads"},
		"secret_key": {Value: "s3-secret-value", Secret: true},
	}}
	e.WithResources(fr)

	s, _ := spec.Parse([]byte(withResources))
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
	if len(fr.applied) != 1 || fr.applied[0] != "shop/uploads" || fr.allowed[0] {
		t.Fatalf("applied %v allowed %v", fr.applied, fr.allowed)
	}
	if len(fr.hosts[0]) != 1 || fr.hosts[0][0] != "10.0.0.1" {
		t.Fatalf("a database is opened to the cluster's nodes: %v", fr.hosts)
	}
	script := strings.Join(runner.scripts, "\n")
	if !strings.Contains(script, "shop-uploads") || !strings.Contains(script, "AWS_SECRET_ACCESS_KEY: s3-secret-value") {
		t.Fatalf("the outputs are not in what was deployed (%d scripts):\n%.600s", len(runner.scripts), script)
	}
	// What is stored of the app has no output in it: they are not the spec.
	if raw, _ := st.App(ctx, app.ID); strings.Contains(string(raw.Spec), "s3-secret-value") {
		t.Fatal("an output was written into the app's spec")
	}
	recs, _ := st.AppResources(ctx, "shop")
	if len(recs) != 1 || recs[0].Status != store.ResourceApplied || recs[0].Module != "aws/s3-bucket" || recs[0].State != "app-shop-uploads" || !strings.Contains(recs[0].Vars, "eu-west-1") {
		t.Fatalf("%+v", recs)
	}

	// Allowing resource changes reaches the runner, and a failure fails the deploy
	// before anything is deployed.
	fr.fail = errors.New("would destroy aws_db_instance.this")
	runner.scripts = nil
	if _, err := e.Deploy(AllowResourceChanges(ctx), app.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err == nil || !strings.Contains(err.Error(), "resource uploads") {
		t.Fatalf("%v", err)
	}
	if !fr.allowed[1] || len(runner.scripts) != 0 {
		t.Fatalf("allowed %v, scripts %d", fr.allowed, len(runner.scripts))
	}
	if r, _ := st.AppResourceOf(ctx, "shop", "uploads"); r.Status != store.ResourceFailed || !strings.Contains(r.Message, "would destroy") || r.Module != "aws/s3-bucket" {
		t.Fatalf("%+v", r)
	}
}

func TestAResourceTakenOutOfTheSpecIsKeptNotDestroyed(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	st.SetPlatformBundle(ctx, clusterID, "x")
	fr := &fakeResources{outputs: map[string]resource.Value{"bucket": {Value: "b"}, "secret_key": {Value: "k", Secret: true}}}
	e.WithResources(fr)
	s, _ := spec.Parse([]byte(withResources))
	app, _ := e.Create(ctx, clusterID, s)
	e.Deploy(ctx, app.ID)
	<-runner.done

	s.Resources, s.Config = nil, nil
	if err := e.Update(ctx, app, s); err != nil {
		t.Fatal(err)
	}
	e.Deploy(ctx, app.ID)
	<-runner.done
	if r, _ := st.AppResourceOf(ctx, "shop", "uploads"); r.Status != store.ResourceDetached || len(fr.destroyed) != 0 {
		t.Fatalf("%+v destroyed %v", r, fr.destroyed)
	}

	// Detached, it can be destroyed by name. One the spec still has cannot.
	if err := e.DestroyResource(ctx, "shop", "uploads", io.Discard); err != nil || len(fr.destroyed) != 1 {
		t.Fatalf("%v %v", err, fr.destroyed)
	}
	if _, err := st.AppResourceOf(ctx, "shop", "uploads"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the record is kept: %v", err)
	}
	if err := e.DestroyResource(ctx, "shop", "nope", io.Discard); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	s2, _ := spec.Parse([]byte(withResources))
	app, _ = st.App(ctx, app.ID)
	if err := e.Update(ctx, app, s2); err != nil {
		t.Fatal(err)
	}
	e.Deploy(ctx, app.ID)
	<-runner.done
	if err := e.DestroyResource(ctx, "shop", "uploads", io.Discard); err == nil || !strings.Contains(err.Error(), "still has uploads") {
		t.Fatalf("%v", err)
	}
}

func TestDeletingAnAppKeepsItsResourcesUnlessToldTo(t *testing.T) {
	ctx := context.Background()
	for _, destroy := range []bool{false, true} {
		runner := &fakeRunner{done: make(chan error, 1)}
		e, st, clusterID := newTestEngine(t, runner)
		st.SetPlatformBundle(ctx, clusterID, "x")
		fr := &fakeResources{outputs: map[string]resource.Value{"bucket": {Value: "b"}, "secret_key": {Value: "k", Secret: true}}}
		e.WithResources(fr)
		s, _ := spec.Parse([]byte(withResources))
		app, _ := e.Create(ctx, clusterID, s)
		e.Deploy(ctx, app.ID)
		<-runner.done
		app, _ = st.App(ctx, app.ID)
		if err := e.RemoveWith(ctx, app, destroy); err != nil {
			t.Fatal(err)
		}
		recs, _ := st.AppResources(ctx, "shop")
		switch {
		case destroy && (len(recs) != 0 || len(fr.destroyed) != 1):
			t.Fatalf("destroy: %+v %v", recs, fr.destroyed)
		case !destroy && (len(recs) != 1 || recs[0].Status != store.ResourceDetached || len(fr.destroyed) != 0):
			t.Fatalf("keep: %+v %v", recs, fr.destroyed)
		}
	}
}

func TestCheckingResourcesRecordsDrift(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	st.SetPlatformBundle(ctx, clusterID, "x")
	e.WithResources(&fakeResources{outputs: map[string]resource.Value{"bucket": {Value: "b"}, "secret_key": {Value: "k", Secret: true}}})
	s, _ := spec.Parse([]byte(withResources))
	app, _ := e.Create(ctx, clusterID, s)
	e.Deploy(ctx, app.ID)
	<-runner.done
	app, _ = st.App(ctx, app.ID)
	if err := e.CheckResources(ctx, app); err != nil {
		t.Fatal(err)
	}
	if r, _ := st.AppResourceOf(ctx, "shop", "uploads"); r.Status != store.ResourceDrifted || !strings.Contains(r.Message, "has been deleted") {
		t.Fatalf("%+v", r)
	}
}

type readOnlyResources struct{ *fakeResources }

func (readOnlyResources) Writable(context.Context, string) error {
	return &store.Precondition{Msg: "the cloud account aws-prod is read-only"}
}

func TestAReadOnlyAccountStopsADeletionBeforeAnythingIsRemoved(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	// Deployed, so removing it would run a script on the cluster.
	st.SetAppStatus(ctx, app.ID, store.AppFailed)
	app, _ = st.App(ctx, app.ID)
	if err := st.SaveAppResource(ctx, store.AppResource{App: app.Name, Name: "db", Kind: "postgres", Account: "aws-prod", Status: store.ResourceApplied}); err != nil {
		t.Fatal(err)
	}
	e.WithResources(readOnlyResources{&fakeResources{}})

	err = e.RemoveWith(ctx, app, true)
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("got %v", err)
	}
	if len(runner.scripts) != 0 {
		t.Fatalf("the app was touched on the cluster before the refusal:\n%s", runner.scripts[0])
	}
	if _, err := st.App(ctx, app.ID); err != nil {
		t.Fatalf("the app is gone: %v", err)
	}
}

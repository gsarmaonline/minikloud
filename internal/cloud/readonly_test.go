package cloud

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// countingProvider counts the calls that would change something.
type countingProvider struct{ writes []string }

func (c *countingProvider) Check(context.Context) error              { return nil }
func (c *countingProvider) SSHUser() string                          { return "root" }
func (c *countingProvider) Options(context.Context) (Options, error) { return Options{}, nil }
func (c *countingProvider) GetServer(_ context.Context, id string) (Server, error) {
	return Server{ID: id, Running: true}, nil
}
func (c *countingProvider) CreateServer(context.Context, ServerSpec) (Server, error) {
	c.writes = append(c.writes, "CreateServer")
	return Server{ID: "1"}, nil
}
func (c *countingProvider) DeleteServer(context.Context, string) error {
	c.writes = append(c.writes, "DeleteServer")
	return nil
}
func (c *countingProvider) SetFirewall(context.Context, Firewall) error {
	c.writes = append(c.writes, "SetFirewall")
	return nil
}
func (c *countingProvider) DeleteFirewall(context.Context, string, string) error {
	c.writes = append(c.writes, "DeleteFirewall")
	return nil
}

func wantReadOnly(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("%s: got %v, want a read-only refusal", what, err)
	}
}

// Every method of Provider is either known to only read, or is stopped by the
// guard. A method added to the interface fails this test until someone decides
// which it is.
func TestEveryProviderMethodIsGuardedOrARead(t *testing.T) {
	reads := map[string]bool{"Check": true, "SSHUser": true, "Options": true, "GetServer": true}
	refused := errors.New("refused")
	inner := &countingProvider{}
	g := reflect.ValueOf(guardedProvider{Provider: inner, may: func(context.Context) error { return refused }})
	iface := reflect.TypeOf((*Provider)(nil)).Elem()
	for i := 0; i < iface.NumMethod(); i++ {
		m := iface.Method(i)
		if reads[m.Name] {
			continue
		}
		args := make([]reflect.Value, m.Type.NumIn())
		for j := range args {
			args[j] = reflect.Zero(m.Type.In(j))
		}
		args[0] = reflect.ValueOf(context.Background())
		out := g.MethodByName(m.Name).Call(args)
		if err, _ := out[len(out)-1].Interface().(error); !errors.Is(err, refused) {
			t.Errorf("%s is not stopped by the guard: if it changes something at the provider, guard it in readonly.go; if it only reads, list it here", m.Name)
		}
	}
	if len(inner.writes) != 0 {
		t.Fatalf("calls reached the provider: %v", inner.writes)
	}
}

func TestTerraformCommandsOnAReadOnlyAccount(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	bin := filepath.Join(dir, "terraform")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$1\" >> "+ran+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	no := func(context.Context) error { return readOnlyError("prod") }
	for _, may := range []guard{no, nil} {
		r := &tfRun{tf: &Terraform{Bin: bin, Dir: dir}, dir: dir, may: may}
		for _, cmd := range []string{"apply", "destroy", "import", "taint", "state", "something-new"} {
			if err := r.command(context.Background(), io.Discard, cmd); err == nil {
				t.Errorf("terraform %s ran (guard nil: %v)", cmd, may == nil)
			}
		}
	}
	if b, _ := os.ReadFile(ran); len(b) != 0 {
		t.Fatalf("terraform was started for:\n%s", b)
	}
	r := &tfRun{tf: &Terraform{Bin: bin, Dir: dir}, dir: dir, may: no}
	for _, cmd := range []string{"init", "plan", "show", "output"} {
		if err := r.command(context.Background(), io.Discard, cmd); err != nil {
			t.Errorf("terraform %s only reads, and was refused: %v", cmd, err)
		}
	}
}

func TestReadOnlyAccountRefusesEveryOperation(t *testing.T) {
	prov := &fakeProvider{}
	p, _, st, c, acct := newProvisioner(t, prov)
	ctx := context.Background()
	spy := &countingProvider{}
	p.provider = func(string, string) (Provider, error) { return spy, nil }

	// A server that was made while the account could still write.
	node, err := st.CreateNode(ctx, store.Node{Name: "prod-1", Host: "203.0.113.5", Port: 22, Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeCluster(ctx, node.ID, &c.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.AddCloudServer(ctx, store.CloudServer{NodeID: node.ID, AccountID: acct.ID, ProviderID: "7", Location: "fsn1", Size: "cx22"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetCloudDesired(ctx, store.CloudDesired{ClusterID: c.ID, AccountID: acct.ID, Size: "cx22", Location: "fsn1", Count: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SetReadOnly(ctx, acct.ID, true); err != nil {
		t.Fatal(err)
	}

	_, err = p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	wantReadOnly(t, "provision", err)
	wantReadOnly(t, "destroy", p.Destroy(ctx, node.ID))
	_, err = p.Replace(ctx, node.ID)
	wantReadOnly(t, "replace", err)
	_, err = p.Reconcile(ctx, c.ID)
	wantReadOnly(t, "reconcile", err)
	_, err = p.ApplyResource(ctx, "shop", "db", spec.Resource{Kind: "postgres", Account: acct.Name}, nil, true, io.Discard)
	wantReadOnly(t, "apply resource", err)
	wantReadOnly(t, "destroy resource", p.DestroyResource(ctx, store.AppResource{App: "shop", Name: "db", Kind: "postgres", Account: acct.Name}, nil, io.Discard))

	if _, err := st.Node(ctx, node.ID); err != nil {
		t.Errorf("a refused destroy forgot the node: %v", err)
	}
	if len(spy.writes) != 0 {
		t.Fatalf("calls that change things reached the provider: %v", spy.writes)
	}
	// Reading still works.
	if _, err := p.Options(ctx, acct.ID); err != nil {
		t.Errorf("options: %v", err)
	}
}

func TestReconcilerLeavesAReadOnlyAccountAlone(t *testing.T) {
	p, _, st, c, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	spy := &countingProvider{}
	p.provider = func(string, string) (Provider, error) { return spy, nil }
	// Servers were asked for, and the job that makes them is due.
	if _, err := st.SetCloudDesired(ctx, store.CloudDesired{ClusterID: c.ID, AccountID: acct.ID, Size: "cx22", Location: "fsn1", Count: 2}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SetReadOnly(ctx, acct.ID, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		p.ReconcileOnce(ctx)
	}
	if running, _ := st.ClusterJobRunning(ctx, c.ID, store.JobCloudProvision); running {
		t.Fatal("a job was started")
	}
	d, err := st.CloudDesiredOf(ctx, c.ID)
	if err != nil || d.Status != store.CloudPending || d.Attempts != 0 {
		t.Fatalf("what was asked for should wait untouched: %+v %v", d, err)
	}
	if len(spy.writes) != 0 {
		t.Fatalf("calls reached the provider: %v", spy.writes)
	}
}

// A client opened while the account could write must stop writing the moment
// the account is made read-only: a job can run for hours.
func TestTurningReadOnlyOnStopsAnOpenClient(t *testing.T) {
	p, _, _, _, acct := newProvisioner(t, &fakeProvider{})
	ctx := context.Background()
	spy := &countingProvider{}
	p.provider = func(string, string) (Provider, error) { return spy, nil }
	prov, _, err := p.open(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prov.CreateServer(ctx, ServerSpec{}); err != nil || len(spy.writes) != 1 {
		t.Fatalf("a writable account should write: %v %v", err, spy.writes)
	}
	if _, err := p.SetReadOnly(ctx, acct.ID, true); err != nil {
		t.Fatal(err)
	}
	_, err = prov.CreateServer(ctx, ServerSpec{})
	wantReadOnly(t, "create", err)
	wantReadOnly(t, "delete", prov.DeleteServer(ctx, "1"))
	wantReadOnly(t, "set firewall", prov.SetFirewall(ctx, Firewall{}))
	wantReadOnly(t, "delete firewall", prov.DeleteFirewall(ctx, "prod", "fsn1"))
	if len(spy.writes) != 1 {
		t.Fatalf("writes after read-only was turned on: %v", spy.writes[1:])
	}
}

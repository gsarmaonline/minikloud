package cloud

import (
	"context"
	"strings"
	"testing"
	"time"

	"minikloud/internal/store"
)

// idle waits until no job makes servers for the cluster, and returns its status.
func idle(t *testing.T, p *Provisioner, clusterID int64) Status {
	t.Helper()
	for i := 0; i < 3000; i++ {
		st, err := p.Status(context.Background(), clusterID)
		if err != nil {
			t.Fatal(err)
		}
		if !st.Working {
			return st
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the job did not end")
	return Status{}
}

// clock is a time the tests move.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newClock(p *Provisioner) *clock {
	c := &clock{t: time.Now()}
	p.now = c.now
	return c
}

func TestAFailedProvisionIsRetried(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{failCreateAt: 2}
	p, nodes, _, c, acct := newProvisioner(t, prov)
	clk := newClock(p)

	if _, err := p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"}); err != nil {
		t.Fatal(err)
	}
	s := idle(t, p, c.ID)
	// One server exists; the cluster remembers it wants two.
	if s.Status != store.CloudPending || s.Count != 2 || s.Actual != 1 || s.Attempts != 1 || !strings.Contains(s.Message, "quota exceeded") {
		t.Fatalf("after the first try: %+v", s)
	}

	// Not before the wait is over.
	prov.mu.Lock()
	prov.failCreateAt = 0
	prov.mu.Unlock()
	p.ReconcileOnce(ctx)
	if s := idle(t, p, c.ID); s.Actual != 1 || s.Attempts != 1 {
		t.Fatalf("it tried again too soon: %+v", s)
	}

	clk.advance(2 * time.Minute)
	p.ReconcileOnce(ctx)
	s = idle(t, p, c.ID)
	if s.Status != store.CloudInSync || s.Actual != 2 || s.Attempts != 0 || s.Message != "" {
		t.Fatalf("after the retry: %+v", s)
	}
	// It made the missing server, and did not touch the first.
	if len(prov.created) != 2 || strings.Join(nodes.installed, ",") != "prod-1:server,prod-2:agent" {
		t.Fatalf("created %d, installs %v", len(prov.created), nodes.installed)
	}
}

func TestRetriesGiveUpAndCanBeAskedAgain(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{failCreateAt: 1} // never works
	p, _, st, c, acct := newProvisioner(t, prov)
	clk := newClock(p)

	p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	idle(t, p, c.ID)
	for i := 0; i < 6; i++ {
		clk.advance(time.Hour)
		p.ReconcileOnce(ctx)
		idle(t, p, c.ID)
	}
	s, _ := p.Status(ctx, c.ID)
	if s.Status != store.CloudFailed || s.Attempts != maxAttempts || !strings.Contains(s.Message, "quota exceeded") {
		t.Fatalf("it should have given up: %+v", s)
	}
	attempts := s.Attempts

	// Giving up is final until someone asks.
	clk.advance(24 * time.Hour)
	p.ReconcileOnce(ctx)
	if s := idle(t, p, c.ID); s.Attempts != attempts {
		t.Fatalf("it tried after giving up: %+v", s)
	}

	// Someone asks: it works now.
	prov.mu.Lock()
	prov.failCreateAt = 0
	prov.mu.Unlock()
	if _, err := p.Reconcile(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if s := idle(t, p, c.ID); s.Status != store.CloudInSync || s.Actual != 1 {
		t.Fatalf("after asking: %+v", s)
	}

	// A request after giving up counts from what exists, not from what was
	// once wanted, so it does not bring back servers nobody wants any more.
	prov2 := &fakeProvider{failCreateAt: 1}
	p2, _, _, c2, acct2 := newProvisioner(t, prov2)
	clk2 := newClock(p2)
	p2.Provision(ctx, c2.ID, acct2.ID, Request{Count: 3, Size: "cx22", Location: "fsn1"})
	for i := 0; i < 6; i++ {
		idle(t, p2, c2.ID)
		clk2.advance(time.Hour)
		p2.ReconcileOnce(ctx)
	}
	if s := idle(t, p2, c2.ID); s.Status != store.CloudFailed || s.Count != 3 {
		t.Fatalf("setup: %+v", s)
	}
	prov2.mu.Lock()
	prov2.failCreateAt = 0
	prov2.mu.Unlock()
	p2.Provision(ctx, c2.ID, acct2.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	if s := idle(t, p2, c2.ID); s.Count != 1 || s.Actual != 1 || s.Status != store.CloudInSync {
		t.Fatalf("a request after giving up: %+v", s)
	}
	_ = st
}

func TestAFailedInstallIsRetriedWithoutNewServers(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{}
	p, nodes, st, c, acct := newProvisioner(t, prov)
	clk := newClock(p)
	nodes.failFor = "prod-1"

	p.Provision(ctx, c.ID, acct.ID, Request{Count: 1, Size: "cx22", Location: "fsn1"})
	s := idle(t, p, c.ID)
	if s.Status != store.CloudPending || !strings.Contains(s.Message, "install k3s on prod-1") {
		t.Fatalf("first try: %+v", s)
	}
	nodes.mu.Lock()
	nodes.failFor = ""
	nodes.mu.Unlock()
	clk.advance(2 * time.Minute)
	p.ReconcileOnce(ctx)
	if s := idle(t, p, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("retry: %+v", s)
	}
	ns, _ := st.CloudNodesOf(ctx, c.ID)
	if len(prov.created) != 1 || len(ns) != 1 || ns[0].K3sStatus != store.K3sInstalled {
		t.Fatalf("created %d servers; node %+v", len(prov.created), ns)
	}
}

func TestDriftIsReportedAndNotFixed(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{}
	p, _, _, c, acct := newProvisioner(t, prov)
	clk := newClock(p)
	p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	if s := idle(t, p, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("setup: %+v", s)
	}

	// Looked at only now and then.
	prov.mu.Lock()
	prov.gone = map[string]bool{"902": true}
	prov.mu.Unlock()
	p.ReconcileOnce(ctx)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync {
		t.Fatalf("it looked too soon: %+v", s)
	}
	clk.advance(observeEvery + time.Second)
	p.ReconcileOnce(ctx)
	s, _ := p.Status(ctx, c.ID)
	if s.Status != store.CloudDrifted || !strings.Contains(s.Message, "prod-2 is gone from the provider") {
		t.Fatalf("a server vanished: %+v", s)
	}
	// Nothing was made or deleted to put it right.
	if len(prov.created) != 2 || len(prov.deleted) != 0 {
		t.Fatalf("it acted on drift: created %d, deleted %v", len(prov.created), prov.deleted)
	}

	// A server that stopped, and then everything fine again.
	prov.mu.Lock()
	prov.gone, prov.stopped = nil, map[string]bool{"901": true}
	prov.mu.Unlock()
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudDrifted || !strings.Contains(s.Message, "prod-1 is not running") {
		t.Fatalf("a server stopped: %+v", s)
	}
	prov.mu.Lock()
	prov.stopped = nil
	prov.mu.Unlock()
	p.Observe(ctx, c.ID)
	if s, _ := p.Status(ctx, c.ID); s.Status != store.CloudInSync || s.Message != "" {
		t.Fatalf("back to normal: %+v", s)
	}
}

func TestDestroyedServersAreNotMadeAgain(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{}
	p, _, st, c, acct := newProvisioner(t, prov)
	clk := newClock(p)
	p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	idle(t, p, c.ID)
	ns, _ := st.CloudNodesOf(ctx, c.ID)
	if err := p.Destroy(ctx, ns[1].ID); err != nil {
		t.Fatal(err)
	}
	s, _ := p.Status(ctx, c.ID)
	if s.Count != 1 || s.Actual != 1 {
		t.Fatalf("after destroy: %+v", s)
	}
	clk.advance(time.Hour)
	p.ReconcileOnce(ctx)
	idle(t, p, c.ID)
	if len(prov.created) != 2 {
		t.Fatalf("a destroyed server was made again: %d created", len(prov.created))
	}

	// Asking for more adds to what is wanted.
	p.Provision(ctx, c.ID, acct.ID, Request{Count: 2, Size: "cx22", Location: "fsn1"})
	if s := idle(t, p, c.ID); s.Count != 3 || s.Actual != 3 || s.Status != store.CloudInSync {
		t.Fatalf("after asking for two more: %+v", s)
	}
}

func TestClusterWithoutDesiredState(t *testing.T) {
	p, _, _, c, _ := newProvisioner(t, &fakeProvider{})
	if _, err := p.Status(context.Background(), c.ID); err != store.ErrNotFound {
		t.Fatalf("status of a cluster minikloud made nothing for: %v", err)
	}
	if _, err := p.Reconcile(context.Background(), c.ID); err != store.ErrNotFound {
		t.Fatalf("reconcile: %v", err)
	}
}

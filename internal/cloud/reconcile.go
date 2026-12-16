package cloud

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"minikloud/internal/store"
)

const (
	// maxAttempts is how many times in a row making a cluster's servers what
	// they should be may fail before minikloud stops trying and says so.
	maxAttempts = 4
	// observeEvery is how often a cluster that is as it should be is looked at.
	observeEvery = 10 * time.Minute
)

// backoff is how long to wait after the nth failure in a row.
func backoff(n int) time.Duration {
	d := time.Minute << max(n-1, 0)
	return min(d, 30*time.Minute)
}

// Observer is what a driver offers to look at a cluster's servers without
// changing them.
type Observer interface {
	// Observe returns how the servers at the provider differ from d, one
	// sentence each; none means they are as wanted.
	Observe(ctx context.Context, d Desired) ([]string, error)
}

// Run reconciles clusters until ctx ends: every interval, each cluster whose
// servers are not what they should be is worked on, and one that is gets a
// look now and then.
//
// The loop only ever makes what was asked for. It creates a server that is
// missing, sets up k3s on one that has none, and retries when that fails. It
// does not delete or replace anything on its own: a server that changed or
// vanished at the provider is reported as drift, because deciding what to do
// about it, with the data that lives there, is for a person.
func (p *Provisioner) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		p.ReconcileOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// remember gives a cluster that has cloud servers but no record of what it
// should have (one made before minikloud kept it) a record of what it has, so it
// is looked at like the others. It asks for nothing new.
func (p *Provisioner) remember(ctx context.Context) {
	clusters, err := p.store.ListClusters(ctx)
	if err != nil {
		return
	}
	for _, c := range clusters {
		if c.Kind != store.KindK3s {
			continue
		}
		if _, err := p.store.CloudDesiredOf(ctx, c.ID); err != store.ErrNotFound {
			continue
		}
		nodes, err := p.store.CloudNodesOf(ctx, c.ID)
		if err != nil || len(nodes) == 0 {
			continue
		}
		cs, err := p.store.CloudServerOf(ctx, nodes[len(nodes)-1].ID)
		if err != nil {
			continue
		}
		d, err := p.store.SetCloudDesired(ctx, store.CloudDesired{ClusterID: c.ID, AccountID: cs.AccountID, Size: cs.Size,
			Location: cs.Location, Count: len(nodes)}, p.now())
		if err == nil {
			_ = p.store.CloudApplied(ctx, c.ID, d.Generation)
		}
	}
}

// ReconcileOnce goes through the clusters once.
func (p *Provisioner) ReconcileOnce(ctx context.Context) {
	p.remember(ctx)
	all, err := p.store.ListCloudDesired(ctx)
	if err != nil {
		return
	}
	now := p.now()
	for _, d := range all {
		switch {
		case d.Status == store.CloudPending && !d.NextAttempt.After(now):
			// What was asked for waits while the account is read-only. It is
			// not tried, so it does not use up its attempts.
			if p.writable(ctx, d.AccountID) != nil {
				continue
			}
			_, _ = p.start(ctx, d)
		case (d.Status == store.CloudInSync || d.Status == store.CloudDrifted) && now.Sub(d.ObservedAt) >= observeEvery:
			p.Observe(ctx, d.ClusterID)
		}
	}
}

// start starts the job that makes a cluster what d says, unless one runs.
func (p *Provisioner) start(ctx context.Context, d store.CloudDesired) (store.Job, error) {
	c, err := p.store.Cluster(ctx, d.ClusterID)
	if err != nil {
		return store.Job{}, err
	}
	job, err := p.store.StartClusterJob(ctx, d.ClusterID, store.JobCloudProvision)
	if err != nil {
		return store.Job{}, err
	}
	// Starting again must not run twice if the job is slow.
	if err := p.store.CloudAttemptStarted(ctx, d.ClusterID, p.now().Add(backoff(d.Attempts+1))); err != nil {
		_ = p.store.FinishJob(ctx, job.ID, err)
		return store.Job{}, err
	}
	p.run(job, c, d)
	return job, nil
}

// Reconcile makes a cluster's servers what they should be now, also when
// retries had given up. It starts the job and returns it.
func (p *Provisioner) Reconcile(ctx context.Context, clusterID int64) (store.Job, error) {
	if d, err := p.store.CloudDesiredOf(ctx, clusterID); err == nil {
		if err := p.writable(ctx, d.AccountID); err != nil {
			return store.Job{}, err
		}
	}
	if err := p.store.ArmCloudDesired(ctx, clusterID); err != nil {
		return store.Job{}, err
	}
	d, err := p.store.CloudDesiredOf(ctx, clusterID)
	if err != nil {
		return store.Job{}, err
	}
	return p.start(ctx, d)
}

// Status is what a cluster's cloud servers should be, and how they are.
type Status struct {
	store.CloudDesired
	// Actual is how many servers minikloud made for the cluster that exist.
	Actual int
	// Working is true while a job is making the servers.
	Working bool
	// Provider is the cloud, and Driver how the servers are managed.
	Provider, Driver string
	// CanAdopt is true when Terraform could take the servers over, and CanExport
	// when there is Terraform to hand out.
	CanAdopt, CanExport bool
}

// Status returns the status of a cluster, or store.ErrNotFound when minikloud
// was never asked to make servers for it.
func (p *Provisioner) Status(ctx context.Context, clusterID int64) (Status, error) {
	// Whether a job runs is read first: a job that ends after this look has
	// recorded its outcome before the rest is read, and one still running
	// says so, so the answer is never "not running" with an outcome missing.
	busy, err := p.store.ClusterJobRunning(ctx, clusterID, store.JobCloudProvision)
	if err != nil {
		return Status{}, err
	}
	d, err := p.store.CloudDesiredOf(ctx, clusterID)
	if err != nil {
		return Status{}, err
	}
	nodes, err := p.store.CloudNodesOf(ctx, clusterID)
	if err != nil {
		return Status{}, err
	}
	st := Status{CloudDesired: d, Actual: len(nodes), Working: busy, Driver: DriverNative}
	if a, err := p.store.CloudAccount(ctx, d.AccountID); err == nil {
		st.Provider = a.Provider
	}
	if len(nodes) > 0 {
		if cs, err := p.store.CloudServerOf(ctx, nodes[0].ID); err == nil {
			st.Driver = driverOrNative(cs.Driver)
		}
		st.CanAdopt = st.Driver == DriverNative && p.tf != nil && adoptableProviders[st.Provider]
		st.CanExport = st.Driver == DriverTerraform || adoptableProviders[st.Provider]
	}
	return st, nil
}

// Observe looks at a cluster's servers and records whether they are as they
// should be. It changes nothing at the provider.
func (p *Provisioner) Observe(ctx context.Context, clusterID int64) {
	d, err := p.store.CloudDesiredOf(ctx, clusterID)
	if err != nil {
		return
	}
	items, err := p.drift(ctx, d)
	now := p.now()
	switch {
	case errors.Is(err, errBusy):
		return // someone is working on it; look again later
	case err != nil:
		_ = p.store.CloudObservedFailed(ctx, clusterID, "could not check: "+err.Error(), now)
	case len(items) > 0:
		_ = p.store.CloudObserved(ctx, clusterID, store.CloudDrifted, strings.Join(items, "; "), now)
	default:
		_ = p.store.CloudObserved(ctx, clusterID, store.CloudInSync, "", now)
	}
}

var errBusy = errors.New("busy")

// drift says how a cluster's servers differ from what they should be.
func (p *Provisioner) drift(ctx context.Context, d store.CloudDesired) ([]string, error) {
	c, err := p.store.Cluster(ctx, d.ClusterID)
	if err != nil {
		return nil, err
	}
	have, err := p.machinesOf(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	var items []string
	if len(have) != d.Count {
		items = append(items, fmt.Sprintf("the cluster has %d servers, and should have %d", len(have), d.Count))
	}
	if len(have) == 0 {
		return items, nil
	}
	if run, _ := p.store.ClusterJobRunning(ctx, c.ID, store.JobCloudProvision); run {
		return nil, errBusy
	}
	prov, account, token, err := p.openWithToken(ctx, d.AccountID)
	if err != nil {
		return nil, err
	}
	name, err := p.driverName(account.Provider, have, c.Tailscale)
	if err != nil {
		return nil, err
	}
	obs, ok := p.driver(name, account, token, prov).(Observer)
	if !ok {
		return items, nil
	}
	more, err := obs.Observe(ctx, Desired{Cluster: c.Name, Location: d.Location, Servers: have, Rules: rulesFor(c, false)})
	if err != nil {
		return nil, err
	}
	return append(items, more...), nil
}

// Observe implements Observer: each server is looked up at the provider.
func (n *native) Observe(ctx context.Context, d Desired) ([]string, error) {
	var items []string
	for _, m := range d.Servers {
		if m.ID == "" {
			continue
		}
		s, err := n.prov.GetServer(ctx, m.ID)
		switch {
		case IsNotFound(err):
			items = append(items, fmt.Sprintf("server %s is gone from the provider", m.Name))
		case err != nil:
			return nil, err
		case !s.Running:
			items = append(items, fmt.Sprintf("server %s is not running", m.Name))
		case s.IP != "" && m.IP != "" && s.IP != m.IP:
			items = append(items, fmt.Sprintf("server %s has the address %s at the provider, and minikloud has %s", m.Name, s.IP, m.IP))
		}
	}
	return items, nil
}

// Observe implements Observer: Terraform's plan, with the configuration
// minikloud would run, is the difference. Terraform refreshes the state first,
// so a server deleted at the provider shows up as one to create.
func (d *tfDriver) Observe(ctx context.Context, want Desired) ([]string, error) {
	name := StateName(want.Cluster)
	svc := d.tf.States
	if _, err := svc.Get(ctx, name); err != nil {
		return nil, err
	}
	id := fmt.Sprintf("observe-%d", time.Now().UnixNano())
	info := []byte(`{"ID":"` + id + `","Operation":"OperationTypePlan","Who":"minikloud","Version":"minikloud"}`)
	if _, err := svc.Lock(ctx, name, info); err != nil {
		if errors.Is(err, store.ErrLocked) {
			return nil, errBusy
		}
		return nil, err
	}
	defer func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = svc.Unlock(bg, name, info)
	}()
	hcl, err := d.hcl(want)
	if err != nil {
		return nil, err
	}
	run := &tfRun{tf: d.tf, dir: d.tf.workDir(name), name: name, lock: id, env: d.env, log: io.Discard}
	if err := run.prepare(ctx); err != nil {
		return nil, err
	}
	changes, err := run.plan(ctx, hcl)
	if err != nil {
		return nil, err
	}
	return changes, nil
}

// plan runs terraform plan and returns what it would change, one line each.
func (r *tfRun) plan(ctx context.Context, hcl string) ([]string, error) {
	if err := r.write(hcl); err != nil {
		return nil, err
	}
	if err := r.command(ctx, io.Discard, "init", "-no-color", "-input=false"); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err := r.command(ctx, &out, "plan", "-no-color", "-input=false", "-lock=false", "-detailed-exitcode")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil, nil // exit 0: nothing to change
	case errors.As(err, &exit) && exit.ExitCode() == 2:
		return planLines(out.String()), nil
	}
	return nil, fmt.Errorf("%w: %s", err, lastLines(out.String(), 5))
}

// planLines picks out of a plan what it would do to which resource.
func planLines(out string) []string {
	var items []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "# ") {
			continue
		}
		for _, verb := range []string{" has been deleted", " will be created", " will be destroyed", " must be replaced", " will be updated in-place"} {
			if strings.Contains(line, verb) && !seen[line] {
				seen[line] = true
				items = append(items, "terraform: "+strings.TrimPrefix(line, "# "))
			}
		}
	}
	if len(items) == 0 {
		items = []string{"terraform plans changes"}
	}
	if len(items) > 6 {
		items = append(items[:6], fmt.Sprintf("and %d more", len(items)-6))
	}
	return items
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

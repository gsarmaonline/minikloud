package cloud

import (
	"context"
	"fmt"
	"io"
	"strings"

	"minikloud/internal/store"
)

// takeOver collects what Terraform needs to take over the servers of a cluster
// that minikloud made through the provider's API: what the provider says each
// server is, and the id of the firewall.
func (p *Provisioner) takeOver(ctx context.Context, c store.Cluster) (Desired, store.CloudAccount, string, error) {
	servers, err := p.machinesOf(ctx, c.ID)
	if err != nil {
		return Desired{}, store.CloudAccount{}, "", err
	}
	if len(servers) == 0 {
		return Desired{}, store.CloudAccount{}, "", invalid("minikloud made no servers for this cluster")
	}
	for _, m := range servers {
		if m.Driver == DriverTerraform {
			return Desired{}, store.CloudAccount{}, "", invalid("the servers of this cluster are managed with Terraform already")
		}
	}
	nodes, err := p.store.CloudNodesOf(ctx, c.ID)
	if err != nil {
		return Desired{}, store.CloudAccount{}, "", err
	}
	cs, err := p.store.CloudServerOf(ctx, nodes[0].ID)
	if err != nil {
		return Desired{}, store.CloudAccount{}, "", err
	}
	account, err := p.store.CloudAccount(ctx, cs.AccountID)
	if err != nil {
		return Desired{}, account, "", err
	}
	if !adoptableProviders[account.Provider] {
		return Desired{}, account, "", invalid("minikloud cannot take over servers at %s: there is no Terraform state for them to go into, and they stay as they are", account.Provider)
	}
	prov, account, token, err := p.openWithToken(ctx, cs.AccountID)
	if err != nil {
		return Desired{}, account, "", err
	}
	for i, m := range servers {
		srv, err := prov.GetServer(ctx, m.ID)
		if IsNotFound(err) {
			return Desired{}, account, "", invalid("server %s is gone from the provider: replace or destroy it first, then take the cluster over", m.Name)
		}
		if err != nil {
			return Desired{}, account, "", err
		}
		if srv.Size != "" {
			servers[i].Size = srv.Size
		}
		if srv.Location != "" {
			servers[i].Location = srv.Location
		}
		if servers[i].Size == "" {
			return Desired{}, account, "", invalid("minikloud does not know the size of server %s", m.Name)
		}
	}
	d := Desired{Cluster: c.Name, Location: servers[0].Location, Servers: servers, Rules: rules, Import: &Import{}}
	if ff, ok := prov.(FirewallFinder); ok {
		id, found, err := ff.FirewallID(ctx, c.Name, d.Location)
		if err != nil {
			return Desired{}, account, "", err
		}
		if found {
			d.Import.Firewall = id
		}
	}
	return d, account, token, nil
}

// Adopt makes Terraform manage the servers of a cluster that minikloud made
// through the provider's API. Nothing at the provider changes: the servers and
// the firewall go into the state as they are. If the plan to do so would
// destroy or replace anything, it stops.
func (p *Provisioner) Adopt(ctx context.Context, clusterID int64) (store.Job, error) {
	if p.tf == nil {
		return store.Job{}, invalid("minikloud has no terraform or tofu to run")
	}
	c, err := p.store.Cluster(ctx, clusterID)
	if err != nil {
		return store.Job{}, err
	}
	if _, account, _, err := p.takeOver(ctx, c); err != nil {
		return store.Job{}, err
	} else if !adoptableProviders[account.Provider] {
		return store.Job{}, invalid("minikloud cannot take over servers at %s", account.Provider)
	} else if err := p.writable(ctx, account.ID); err != nil {
		return store.Job{}, err
	}
	job, err := p.store.StartClusterJob(ctx, clusterID, store.JobCloudProvision)
	if err != nil {
		return store.Job{}, err
	}
	go p.nodes.RunJob(job, jobTimeout, func(ctx context.Context, log io.Writer) error {
		fmt.Fprintf(log, "==> Taking over the servers of %s with Terraform\n", c.Name)
		d, account, token, err := p.takeOver(ctx, c)
		if err != nil {
			return err
		}
		drv, ok := p.tf.Driver(account.Provider, token, p.guardFor(account.ID)).(*tfDriver)
		if !ok {
			return fmt.Errorf("no Terraform driver for %s", account.Provider)
		}
		if err := drv.Adopt(ctx, d, log); err != nil {
			return err
		}
		nodes, err := p.store.CloudNodesOf(ctx, c.ID)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			size := ""
			for _, m := range d.Servers {
				if m.Name == n.Name {
					size = m.Size
				}
			}
			if err := p.store.SetCloudServerDriver(ctx, n.ID, DriverTerraform, size); err != nil {
				return err
			}
		}
		fmt.Fprintf(log, "The servers of %s are managed with Terraform now.\n", c.Name)
		return nil
	}, func(context.Context, error) {})
	return job, nil
}

// exportNative is the Terraform for servers minikloud made through the
// provider's API: the configuration, and the import blocks that bring the
// servers and the firewall into a state of your own.
func (p *Provisioner) exportNative(ctx context.Context, c store.Cluster) (map[string]string, error) {
	d, account, _, err := p.takeOver(ctx, c)
	if err != nil {
		return nil, err
	}
	hcl, err := hclFor(account.Provider, d)
	if err != nil {
		return nil, err
	}
	var env []string
	switch account.Provider {
	case Hetzner:
		env = []string{"export HCLOUD_TOKEN=..."}
	}
	return map[string]string{
		"main.tf": hcl,
		"README.md": "# Terraform for the cluster " + c.Name + "\n\n" +
			"minikloud made these servers through the provider's API. `main.tf` describes them, and its `import` blocks bring\n" +
			"the servers and the firewall into a Terraform state of your own, as they are:\n\n" +
			"1. " + strings.Join(env, "; ") + "\n" +
			"2. `terraform init && terraform plan` should show only imports (and no destroy or replace).\n" +
			"3. `terraform apply`.\n\n" +
			"After that, change these servers with Terraform and not with minikloud: both would otherwise change the same\n" +
			"servers. To keep minikloud managing them, use *Manage with Terraform* in minikloud instead; that puts the state\n" +
			"in minikloud, where you can still reach it (see the README of the minikloud repository, Terraform state).\n",
	}, nil
}

// Replace makes a new server in the place of one: the server at the provider is
// deleted, if it is still there, and another of the same size is created, which
// becomes a node of the cluster and gets k3s. Whatever was on the old server is
// gone, so it is refused while the cluster has apps, as Destroy is.
//
// It is for a server that is gone, or broken. minikloud never does it by
// itself: what to do with a vanished server, and with its data, is a decision.
func (p *Provisioner) Replace(ctx context.Context, nodeID int64) (store.Job, error) {
	cs, err := p.store.CloudServerOf(ctx, nodeID)
	if err != nil {
		if err == store.ErrNotFound {
			return store.Job{}, invalid("minikloud did not create this machine, so it will not replace it")
		}
		return store.Job{}, err
	}
	node, err := p.store.Node(ctx, nodeID)
	if err != nil {
		return store.Job{}, err
	}
	if err := p.writable(ctx, cs.AccountID); err != nil {
		return store.Job{}, err
	}
	if node.ClusterID == nil {
		return store.Job{}, invalid("this server is in no cluster")
	}
	clusterID := *node.ClusterID
	want, err := p.store.CloudDesiredOf(ctx, clusterID)
	if err != nil {
		return store.Job{}, err
	}
	size := cs.Size
	if size == "" {
		size = want.Size
	}
	if size == "" {
		return store.Job{}, invalid("minikloud does not know the size of this server, so it cannot make another like it")
	}
	if err := p.Destroy(ctx, nodeID); err != nil {
		return store.Job{}, err
	}
	job, err := p.Provision(ctx, clusterID, cs.AccountID, Request{Count: 1, Size: size, Location: cs.Location})
	if err != nil {
		// The old server is gone and the new one could not be started: keep
		// what the cluster should have, so the loop makes it.
		_, _ = p.store.SetCloudDesired(ctx, store.CloudDesired{ClusterID: clusterID, AccountID: cs.AccountID, Size: size,
			Location: cs.Location, Count: want.Count}, p.now())
		return store.Job{}, fmt.Errorf("the old server is destroyed, and its replacement could not be started (minikloud will try again): %w", err)
	}
	return job, nil
}

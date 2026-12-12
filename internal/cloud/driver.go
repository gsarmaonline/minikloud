package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// A Driver makes a cluster's servers at a provider match what minikloud wants.
//
// minikloud's database holds the wanted state; a driver is the way it becomes
// real. The native driver calls the provider's API server by server. Another
// driver can generate infrastructure-as-code from the same Desired and apply
// it, so the code that provisions clusters does not know which one ran.
type Driver interface {
	// Apply makes the servers of one cluster in one location match d. It
	// returns the servers that exist afterwards, even when it fails, so a
	// caller can tell what was made before the failure.
	Apply(ctx context.Context, d Desired, log io.Writer) (Result, error)
}

// Machine is a server of a cluster.
type Machine struct {
	Name string
	// ID is the provider's id of the server; empty for one still to create.
	ID string
	// IP is the public IPv4 address. It is set for an existing server, and
	// the driver fills it in for a new one.
	IP string

	// Driver is how an existing server is managed.
	Driver string
	// Location is where the server is, or is to be created.
	Location string

	// Size, Image and UserData say how to create a new server. Size is kept
	// for an existing one too: Terraform describes every server it manages.
	Size     string
	Image    string
	UserData string
}

// FirewallRules are what a cluster's servers allow in.
type FirewallRules struct {
	// Public are the TCP ports open to the internet.
	Public []int
	// PeerTCP and PeerUDP are open only to the cluster's own servers.
	PeerTCP []int
	PeerUDP []int
}

// Desired is what one cluster should have in one location.
type Desired struct {
	// Cluster is the cluster's name. The provider labels its servers and
	// firewall with it. Empty means the servers belong to no cluster and have
	// no firewall.
	Cluster  string
	Location string
	// Servers are all the servers the cluster should have: the ones that
	// exist (with an ID) and the ones to create (without). A cluster with no
	// servers has no firewall.
	Servers []Machine
	// Remove are existing servers to delete. A driver that keeps state of its
	// own already knows this from Servers; a driver without one needs it.
	Remove []Machine
	Rules  FirewallRules
	// Import says that the servers that exist, and the firewall, were not made
	// by this driver, and are to be taken over as they are. Only Terraform
	// needs it: it has no state for them yet.
	Import *Import
	// Created is called for each server once it runs, before the driver goes
	// on, so the caller records it at once. When it returns an error the
	// driver deletes the server again and stops.
	Created func(ctx context.Context, m Machine) error
}

// Import is what a driver takes over.
type Import struct {
	// Firewall is the provider's id of the cluster's firewall; empty when
	// there is none.
	Firewall string
}

// Result is what exists after an Apply.
type Result struct {
	Servers []Machine
}

// native drives a provider through its API, one call at a time.
type native struct {
	prov        Provider
	poll        time.Duration
	runningWait time.Duration
}

func (n *native) Apply(ctx context.Context, d Desired, log io.Writer) (res Result, err error) {
	for _, m := range d.Servers {
		if m.ID != "" {
			res.Servers = append(res.Servers, m)
		}
	}

	for i, m := range d.Remove {
		if err := n.prov.DeleteServer(ctx, m.ID); err != nil {
			// It is still there, along with the ones not tried yet.
			res.Servers = append(res.Servers, d.Remove[i:]...)
			return res, fmt.Errorf("delete the server at the provider: %w", err)
		}
	}

	created := false
	for _, m := range d.Servers {
		if m.ID != "" {
			continue
		}
		created = true
		fmt.Fprintf(log, "Creating %s\n", m.Name)
		srv, err := n.prov.CreateServer(ctx, ServerSpec{Name: m.Name, Size: m.Size, Location: d.Location, Image: m.Image,
			UserData: m.UserData, Cluster: d.Cluster})
		if err != nil {
			return res, fmt.Errorf("create %s: %w", m.Name, err)
		}
		// A server that exists and that the caller does not know of would be
		// billed and forgotten, so a failure from here on deletes it again.
		up, err := n.waitRunning(ctx, srv.ID)
		if err != nil {
			n.discard(log, srv.ID)
			return res, fmt.Errorf("%s did not start: %w", m.Name, err)
		}
		fmt.Fprintf(log, "%s is running at %s\n", m.Name, up.IP)
		m.ID, m.IP = srv.ID, up.IP
		if d.Created != nil {
			if err := d.Created(ctx, m); err != nil {
				n.discard(log, srv.ID)
				return res, err
			}
		}
		res.Servers = append(res.Servers, m)
	}

	if d.Cluster == "" {
		return res, nil
	}
	if len(res.Servers) == 0 {
		return res, n.deleteFirewall(ctx, d)
	}
	if created {
		fmt.Fprintf(log, "==> Opening the firewall between the servers\n")
	}
	f := Firewall{Cluster: d.Cluster, Location: d.Location,
		Public: d.Rules.Public, PeerTCP: d.Rules.PeerTCP, PeerUDP: d.Rules.PeerUDP}
	for _, m := range res.Servers {
		f.Peers = append(f.Peers, m.IP)
	}
	if err := n.prov.SetFirewall(ctx, f); err != nil {
		return res, fmt.Errorf("the firewall could not be updated: %w", err)
	}
	return res, nil
}

// discard deletes a server that was created and then not used.
func (n *native) discard(log io.Writer, id string) {
	bg, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := n.prov.DeleteServer(bg, id); err != nil {
		fmt.Fprintf(log, "Could not delete server %s again: %v. Delete it at the provider.\n", id, err)
		return
	}
	fmt.Fprintf(log, "Deleted server %s, which was not set up.\n", id)
}

// deleteFirewall deletes the firewall of a cluster that has no servers left.
// A provider refuses to delete a firewall while the server it was on is still
// being deleted, so this tries again for a little while.
func (n *native) deleteFirewall(ctx context.Context, d Desired) error {
	var err error
	for i := 0; i < 36; i++ {
		if err = n.prov.DeleteFirewall(ctx, d.Cluster, d.Location); err == nil {
			return nil
		}
		if sleep(ctx, n.poll) != nil {
			break
		}
	}
	return fmt.Errorf("the firewall minikloud-%s could not be deleted: %w", d.Cluster, err)
}

func (n *native) waitRunning(ctx context.Context, id string) (Server, error) {
	ctx, cancel := context.WithTimeout(ctx, n.runningWait)
	defer cancel()
	for {
		s, err := n.prov.GetServer(ctx, id)
		if err != nil {
			return Server{}, err
		}
		if s.Running && s.IP != "" {
			return s, nil
		}
		if err := sleep(ctx, n.poll); err != nil {
			return Server{}, errors.New("it was not running in time")
		}
	}
}

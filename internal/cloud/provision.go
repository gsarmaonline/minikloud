package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

// Nodes is what the provisioner needs of the node manager.
type Nodes interface {
	PublicKey() string
	Check(ctx context.Context, id int64) (store.Node, error)
	StartK3sInstall(ctx context.Context, nodeID int64) (store.Job, error)
	RunJob(job store.Job, timeout time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error))
}

// Request is what to create for a cluster.
type Request struct {
	Count    int    `json:"count"`
	Size     string `json:"size"`
	Location string `json:"location"`
}

// MaxServers bounds one request, so a typo cannot create a hundred servers.
const MaxServers = 5

const (
	image          = "ubuntu-24.04"
	jobTimeout     = 2 * time.Hour
	sshWait        = 8 * time.Minute
	runningWait    = 5 * time.Minute
	installWait    = 45 * time.Minute
	defaultPoll    = 5 * time.Second
	clusterNameLen = 50
)

var (
	accountNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	optionNameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,31}$`)
	tokenRe       = regexp.MustCompile(`^[\x21-\x7e]{8,256}$`)
)

// Provisioner creates servers for clusters.
type Provisioner struct {
	store *store.Store
	nodes Nodes
	box   *secrets.Box
	// provider opens a provider client; tests replace it.
	provider func(kind, token string) (Provider, error)
	poll     time.Duration
	// How long each wait lasts before the job gives up.
	runningWait, sshWait, installWait time.Duration
}

// NewProvisioner returns a Provisioner.
func NewProvisioner(st *store.Store, nodes Nodes, box *secrets.Box) *Provisioner {
	return &Provisioner{store: st, nodes: nodes, box: box, provider: New, poll: defaultPoll,
		runningWait: runningWait, sshWait: sshWait, installWait: installWait}
}

func invalid(format string, a ...any) error {
	return &store.Precondition{Msg: fmt.Sprintf(format, a...)}
}

func (p *Provisioner) open(ctx context.Context, accountID int64) (Provider, store.CloudAccount, error) {
	a, err := p.store.CloudAccount(ctx, accountID)
	if err != nil {
		return nil, a, err
	}
	token, err := p.box.Open(a.Token)
	if err != nil {
		return nil, a, fmt.Errorf("the token of account %s cannot be opened: %w", a.Name, err)
	}
	prov, err := p.provider(a.Provider, string(token))
	return prov, a, err
}

// AddAccount saves a provider token after proving it works.
func (p *Provisioner) AddAccount(ctx context.Context, name, kind, token string) (store.CloudAccount, error) {
	if !accountNameRe.MatchString(name) {
		return store.CloudAccount{}, invalid("name the account with lowercase letters, digits and hyphens")
	}
	if !tokenRe.MatchString(token) {
		return store.CloudAccount{}, invalid("the API token is not valid")
	}
	prov, err := p.provider(kind, token)
	if err != nil {
		return store.CloudAccount{}, invalid("%v", err)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := prov.Check(cctx); err != nil {
		return store.CloudAccount{}, invalid("the provider did not accept this token: %v", err)
	}
	sealed, err := p.box.Seal([]byte(token))
	if err != nil {
		return store.CloudAccount{}, err
	}
	return p.store.CreateCloudAccount(ctx, name, kind, sealed)
}

// Options lists the locations and sizes of an account's provider.
func (p *Provisioner) Options(ctx context.Context, accountID int64) (Options, error) {
	prov, _, err := p.open(ctx, accountID)
	if err != nil {
		return Options{}, err
	}
	return prov.Options(ctx)
}

func userData(publicKey string) string {
	return "#cloud-config\ndisable_root: false\npackage_update: false\nssh_authorized_keys:\n  - " + strings.TrimSpace(publicKey) + "\n"
}

// Provision starts a job that creates servers for a cluster, makes them nodes,
// and installs k3s on them. The first server of a cluster becomes its k3s
// server; the others join it.
func (p *Provisioner) Provision(ctx context.Context, clusterID, accountID int64, req Request) (store.Job, error) {
	c, err := p.store.Cluster(ctx, clusterID)
	if err != nil {
		return store.Job{}, err
	}
	if c.Kind != store.KindK3s {
		return store.Job{}, invalid("servers can only be added to a cluster minikloud builds")
	}
	if req.Count < 1 || req.Count > MaxServers {
		return store.Job{}, invalid("create between 1 and %d servers at a time", MaxServers)
	}
	if !optionNameRe.MatchString(req.Size) || !optionNameRe.MatchString(req.Location) {
		return store.Job{}, invalid("choose a size and a location")
	}
	prov, account, err := p.open(ctx, accountID)
	if err != nil {
		return store.Job{}, err
	}
	job, err := p.store.StartClusterJob(ctx, clusterID, store.JobCloudProvision)
	if err != nil {
		return store.Job{}, err
	}
	go p.nodes.RunJob(job, jobTimeout, func(ctx context.Context, log io.Writer) error {
		return p.provision(ctx, log, prov, account, c, req)
	}, func(context.Context, error) {})
	return job, nil
}

// nodeName picks the next free name of a server of a cluster.
func (p *Provisioner) nodeName(ctx context.Context, cluster string) (string, error) {
	nodes, err := p.store.ListNodes(ctx)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, n := range nodes {
		taken[n.Name] = true
	}
	base := cluster
	if len(base) > clusterNameLen {
		base = base[:clusterNameLen]
	}
	for i := 1; ; i++ {
		if name := fmt.Sprintf("%s-%d", base, i); !taken[name] {
			return name, nil
		}
	}
}

func (p *Provisioner) provision(ctx context.Context, log io.Writer, prov Provider, account store.CloudAccount, c store.Cluster, req Request) (err error) {
	fmt.Fprintf(log, "==> Creating %d %s server(s) in %s at %s\n", req.Count, req.Size, req.Location, account.Provider)

	// A server that exists at the provider and is not yet a node would be
	// billed and forgotten if a later step failed, so it is deleted again.
	// Once it is a node, it is visible and can be destroyed from the UI.
	var unrecorded []string
	defer func() {
		if err == nil || len(unrecorded) == 0 {
			return
		}
		bg, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, id := range unrecorded {
			if derr := prov.DeleteServer(bg, id); derr != nil {
				fmt.Fprintf(log, "Could not delete server %s again: %v. Delete it at the provider.\n", id, derr)
			} else {
				fmt.Fprintf(log, "Deleted server %s, which was not set up.\n", id)
			}
		}
	}()

	var created []store.Node
	for i := 0; i < req.Count; i++ {
		name, err := p.nodeName(ctx, c.Name)
		if err != nil {
			return err
		}
		fmt.Fprintf(log, "Creating %s\n", name)
		srv, err := prov.CreateServer(ctx, ServerSpec{Name: name, Size: req.Size, Location: req.Location, Image: image,
			UserData: userData(p.nodes.PublicKey()), Cluster: c.Name})
		if err != nil {
			return fmt.Errorf("create %s: %w", name, err)
		}
		unrecorded = append(unrecorded, srv.ID)
		srv, err = p.waitRunning(ctx, prov, srv.ID)
		if err != nil {
			return fmt.Errorf("%s did not start: %w", name, err)
		}
		fmt.Fprintf(log, "%s is running at %s\n", name, srv.IP)

		node, err := p.store.CreateNode(ctx, store.Node{Name: name, Host: srv.IP, Port: 22, Username: prov.SSHUser()})
		if err != nil {
			return fmt.Errorf("register %s: %w", name, err)
		}
		if err := p.store.SetNodeCluster(ctx, node.ID, &c.ID); err != nil {
			_ = p.store.ForgetNode(ctx, node.ID)
			return err
		}
		if err := p.store.AddCloudServer(ctx, store.CloudServer{NodeID: node.ID, AccountID: account.ID, ProviderID: srv.ID, Location: req.Location}); err != nil {
			_ = p.store.ForgetNode(ctx, node.ID)
			return err
		}
		unrecorded = unrecorded[:len(unrecorded)-1]
		created = append(created, node)
	}

	fmt.Fprintf(log, "==> Opening the firewall between the servers\n")
	if err := p.syncFirewall(ctx, prov, c, req.Location); err != nil {
		return fmt.Errorf("firewall: %w", err)
	}

	for _, n := range created {
		fmt.Fprintf(log, "==> Waiting for SSH on %s\n", n.Name)
		if err := p.waitSSH(ctx, n.ID); err != nil {
			return fmt.Errorf("%s: %w", n.Name, err)
		}
	}
	for _, n := range created {
		fmt.Fprintf(log, "==> Installing k3s on %s\n", n.Name)
		if err := p.install(ctx, n.ID); err != nil {
			return fmt.Errorf("install k3s on %s: %w", n.Name, err)
		}
		fmt.Fprintf(log, "k3s is installed on %s\n", n.Name)
	}
	return nil
}

func (p *Provisioner) waitRunning(ctx context.Context, prov Provider, id string) (Server, error) {
	ctx, cancel := context.WithTimeout(ctx, p.runningWait)
	defer cancel()
	for {
		s, err := prov.GetServer(ctx, id)
		if err != nil {
			return Server{}, err
		}
		if s.Running && s.IP != "" {
			return s, nil
		}
		if err := sleep(ctx, p.poll); err != nil {
			return Server{}, errors.New("it was not running in time")
		}
	}
}

// waitSSH waits until minikloud can log in: cloud-init has installed its key.
func (p *Provisioner) waitSSH(ctx context.Context, nodeID int64) error {
	ctx, cancel := context.WithTimeout(ctx, p.sshWait)
	defer cancel()
	var last string
	for {
		n, err := p.nodes.Check(ctx, nodeID)
		if err == nil && n.Status == store.NodeOnline {
			return nil
		}
		if err != nil {
			last = err.Error()
		} else {
			last = n.LastError
		}
		if err := sleep(ctx, p.poll); err != nil {
			if last == "" {
				last = "no answer"
			}
			return fmt.Errorf("SSH did not come up: %s", last)
		}
	}
}

// install installs k3s on a node and waits for the job to end.
func (p *Provisioner) install(ctx context.Context, nodeID int64) error {
	job, err := p.nodes.StartK3sInstall(ctx, nodeID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.installWait)
	defer cancel()
	for {
		j, err := p.store.Job(ctx, job.ID)
		if err != nil {
			return err
		}
		switch j.Status {
		case store.JobSucceeded:
			return nil
		case store.JobFailed:
			if j.Error != "" {
				return errors.New(j.Error)
			}
			return errors.New("the install job failed")
		}
		if err := sleep(ctx, p.poll); err != nil {
			return errors.New("the install did not finish in time")
		}
	}
}

// syncFirewall lets the cluster's cloud servers reach each other's k3s ports,
// and nobody else.
func (p *Provisioner) syncFirewall(ctx context.Context, prov Provider, c store.Cluster, location string) error {
	nodes, err := p.store.CloudNodesOf(ctx, c.ID)
	if err != nil {
		return err
	}
	f := Firewall{Cluster: c.Name, Location: location,
		Public:  []int{22, 80, 443},
		PeerTCP: []int{6443, 10250}, // the Kubernetes API, and the kubelet
		PeerUDP: []int{8472},        // flannel's VXLAN between nodes
	}
	for _, n := range nodes {
		f.Peers = append(f.Peers, n.Host)
	}
	return prov.SetFirewall(ctx, f)
}

// Destroy deletes the cloud server of a node, and the node. The data on the
// server goes with it, so it is refused while the cluster has apps.
func (p *Provisioner) Destroy(ctx context.Context, nodeID int64) error {
	cs, err := p.store.CloudServerOf(ctx, nodeID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return invalid("minikloud did not create this machine, so it will not delete it")
		}
		return err
	}
	node, err := p.store.Node(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.ClusterID != nil {
		apps, err := p.store.ClusterAppCount(ctx, *node.ClusterID)
		if err != nil {
			return err
		}
		if apps > 0 {
			return invalid("the cluster has apps, and their data lives on its servers: delete the apps first")
		}
	}
	prov, _, err := p.open(ctx, cs.AccountID)
	if err != nil {
		return err
	}
	if err := prov.DeleteServer(ctx, cs.ProviderID); err != nil {
		return fmt.Errorf("delete the server at the provider: %w", err)
	}
	if err := p.store.ForgetNode(ctx, nodeID); err != nil {
		return err
	}
	if node.ClusterID == nil {
		return nil
	}
	c, err := p.store.Cluster(ctx, *node.ClusterID)
	if err != nil {
		return nil
	}
	left, err := p.store.CloudNodesOf(ctx, c.ID)
	if err != nil {
		return nil
	}
	if len(left) == 0 {
		// The last server is gone: the firewall has nothing to protect. A
		// provider refuses to delete a firewall while the server it was on is
		// still being deleted, so this tries again for a little while.
		var ferr error
		for i := 0; i < 36; i++ {
			if ferr = prov.DeleteFirewall(ctx, c.Name, cs.Location); ferr == nil {
				return nil
			}
			if sleep(ctx, p.poll) != nil {
				break
			}
		}
		return fmt.Errorf("the server is destroyed, but its firewall minikloud-%s could not be deleted: %w", c.Name, ferr)
	}
	_ = p.syncFirewall(ctx, prov, c, cs.Location)
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

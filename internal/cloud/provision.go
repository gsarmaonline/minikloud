package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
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
	// JoinTailnet installs Tailscale on a node and joins it to the tailnet,
	// and returns the node's tailnet address.
	JoinTailnet(ctx context.Context, nodeID int64, authKey string, log io.Writer) (string, error)
	RunJob(job store.Job, timeout time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error))
}

// Request is what to create for a cluster.
type Request struct {
	Count    int    `json:"count"`
	Size     string `json:"size"`
	Location string `json:"location"`
	// Tailscale puts the cluster's servers on the tailnet: minikloud reaches
	// them there, they reach each other there, and SSH is closed to the
	// internet. It can only be chosen with the first servers of a cluster.
	Tailscale bool `json:"tailscale"`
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
	// sources opens what imports a kind of thing from a provider; tests replace it.
	sources func(provider, kind, token string) (source, error)
	// tf manages servers with Terraform; nil when there is none to run.
	tf   *Terraform
	poll time.Duration
	// now is the time; tests move it.
	now func() time.Time
	// How long each wait lasts before the job gives up.
	runningWait, sshWait, installWait time.Duration
}

// NewProvisioner returns a Provisioner.
func NewProvisioner(st *store.Store, nodes Nodes, box *secrets.Box) *Provisioner {
	return &Provisioner{store: st, nodes: nodes, box: box, provider: New, sources: newSource, poll: defaultPoll, now: time.Now,
		runningWait: runningWait, sshWait: sshWait, installWait: installWait}
}

// WithTerraform makes the Provisioner manage the servers of new clusters with
// Terraform where it has the code for the provider. A cluster keeps the way its
// servers were made.
func (p *Provisioner) WithTerraform(t *Terraform) *Provisioner {
	p.tf = t
	return p
}

func invalid(format string, a ...any) error {
	return &store.Precondition{Msg: fmt.Sprintf(format, a...)}
}

func (p *Provisioner) open(ctx context.Context, accountID int64) (Provider, store.CloudAccount, error) {
	prov, a, _, err := p.openWithToken(ctx, accountID)
	return prov, a, err
}

func (p *Provisioner) openWithToken(ctx context.Context, accountID int64) (Provider, store.CloudAccount, string, error) {
	a, err := p.store.CloudAccount(ctx, accountID)
	if err != nil {
		return nil, a, "", err
	}
	token, err := p.box.Open(a.Token)
	if err != nil {
		return nil, a, "", fmt.Errorf("the token of account %s cannot be opened: %w", a.Name, err)
	}
	prov, err := p.provider(a.Provider, string(token))
	if err != nil {
		return nil, a, "", err
	}
	return guardedProvider{Provider: prov, may: p.guardFor(a.ID)}, a, string(token), nil
}

// AddAccount saves a provider token after proving it works.
func (p *Provisioner) AddAccount(ctx context.Context, name, kind, token string) (store.CloudAccount, error) {
	return p.AddAccountAs(ctx, name, kind, token, false)
}

// AddAccountAs saves a provider token after proving it works, read-only from
// the start when readOnly is set.
func (p *Provisioner) AddAccountAs(ctx context.Context, name, kind, token string, readOnly bool) (store.CloudAccount, error) {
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
	return p.store.CreateCloudAccount(ctx, name, kind, sealed, readOnly)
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

// Provision asks for more servers in a cluster: it raises what the cluster
// should have by req.Count, and starts the job that makes it so. If that job
// fails, minikloud tries again by itself (see Run), so a quota that was full a
// minute ago does not leave the cluster short for good.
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
	if _, _, _, err := p.openWithToken(ctx, accountID); err != nil {
		return store.Job{}, err
	}
	if err := p.writable(ctx, accountID); err != nil {
		return store.Job{}, err
	}
	have, err := p.machinesOf(ctx, c.ID)
	if err != nil {
		return store.Job{}, err
	}
	account, err := p.store.CloudAccount(ctx, accountID)
	if err != nil {
		return store.Job{}, err
	}
	if err := p.chooseTailscale(ctx, &c, account.Provider, req.Tailscale); err != nil {
		return store.Job{}, err
	}
	if _, err := p.driverName(account.Provider, have, c.Tailscale); err != nil {
		return store.Job{}, invalid("%v", err)
	}
	if account.Provider == AWS {
		for _, m := range have {
			if m.Location != "" && m.Location != req.Location {
				return store.Job{}, invalid("the servers of a cluster at AWS are in one region: this cluster's are in %s", m.Location)
			}
		}
	}
	job, err := p.store.StartClusterJob(ctx, clusterID, store.JobCloudProvision)
	if err != nil {
		return store.Job{}, err
	}

	// What was asked for before still counts, unless it was given up on: then
	// the request is for this many more than there are.
	base := len(have)
	if d, err := p.store.CloudDesiredOf(ctx, c.ID); err == nil && d.Status != store.CloudFailed && d.Count > base {
		base = d.Count
	}
	d, err := p.store.SetCloudDesired(ctx, store.CloudDesired{ClusterID: c.ID, AccountID: accountID, Size: req.Size,
		Location: req.Location, Count: base + req.Count}, p.now().Add(backoff(1)))
	if err != nil {
		_ = p.store.FinishJob(ctx, job.ID, err)
		return store.Job{}, err
	}
	p.run(job, c, d)
	return job, nil
}

// chooseTailscale settles whether a cluster's servers are on the tailnet. It
// is chosen once, with the servers it concerns: a cluster that has servers on
// their public addresses cannot be mixed with ones on the tailnet.
func (p *Provisioner) chooseTailscale(ctx context.Context, c *store.Cluster, provider string, want bool) error {
	if c.Tailscale {
		return p.tailscaleReady(ctx, provider)
	}
	if !want {
		return nil
	}
	if provider != Hetzner {
		return invalid("Tailscale is available for servers at Hetzner Cloud for now")
	}
	all, err := p.store.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range all {
		if n.ClusterID != nil && *n.ClusterID == c.ID {
			return invalid("this cluster already has servers, which are reached at their public addresses: Tailscale is chosen with a cluster's first servers")
		}
	}
	if err := p.tailscaleReady(ctx, provider); err != nil {
		return err
	}
	if err := p.store.SetClusterTailscale(ctx, c.ID, true); err != nil {
		return err
	}
	c.Tailscale = true
	return nil
}

func (p *Provisioner) tailscaleReady(ctx context.Context, provider string) error {
	if provider != Hetzner {
		return invalid("Tailscale is available for servers at Hetzner Cloud for now")
	}
	if _, err := p.tailscaleKey(ctx); err != nil {
		return err
	}
	return nil
}

// tailscaleKey is the auth key servers join the tailnet with.
func (p *Provisioner) tailscaleKey(ctx context.Context) (string, error) {
	sealed, err := p.store.TailscaleKey(ctx)
	if err != nil {
		return "", err
	}
	if sealed == nil {
		return "", invalid("save a Tailscale auth key in Settings first: the servers join the tailnet with it")
	}
	key, err := p.box.Open(sealed)
	if err != nil {
		return "", fmt.Errorf("the Tailscale auth key cannot be opened: %w", err)
	}
	return string(key), nil
}

// run starts the job that makes a cluster's servers what d says. The cluster's
// job slot is taken already.
func (p *Provisioner) run(job store.Job, c store.Cluster, d store.CloudDesired) {
	go p.nodes.RunJob(job, jobTimeout, func(ctx context.Context, log io.Writer) error {
		return p.converge(ctx, log, c, d)
	}, func(ctx context.Context, err error) {
		if err == nil {
			_ = p.store.CloudApplied(ctx, c.ID, d.Generation)
			return
		}
		n := d.Attempts + 1
		_ = p.store.CloudAttemptFailed(ctx, c.ID, d.Generation, err.Error(), p.now().Add(backoff(n)), n >= maxAttempts)
	})
}

// driverName picks how the servers of a cluster are managed: the way the ones
// it has were made, or for a cluster with none, Terraform when it can.
func (p *Provisioner) driverName(kind string, have []Machine, tailscale bool) (string, error) {
	if tailscale {
		// Terraform describes servers without the tailnet step.
		return DriverNative, nil
	}
	if len(have) > 0 {
		if have[0].Driver == DriverTerraform && p.tf == nil {
			return "", errors.New("the servers of this cluster are managed with Terraform, and minikloud has none to run: install terraform or tofu")
		}
		return driverOrNative(have[0].Driver), nil
	}
	if p.tf != nil && terraformProviders[kind] {
		return DriverTerraform, nil
	}
	return DriverNative, nil
}

func driverOrNative(d string) string {
	if d == "" {
		return DriverNative
	}
	return d
}

// driver returns what applies a cluster's servers at a provider.
func (p *Provisioner) driver(name string, account store.CloudAccount, token string, prov Provider) Driver {
	if name == DriverTerraform && p.tf != nil {
		return p.tf.Driver(account.Provider, token, p.guardFor(account.ID))
	}
	return &native{prov: prov, poll: p.poll, runningWait: p.runningWait}
}

// rules are what the servers of a cluster allow in: SSH and web traffic from
// anywhere, and k3s's own ports only between the servers.
var rules = FirewallRules{
	Public:  []int{22, 80, 443},
	PeerTCP: []int{6443, 10250}, // the Kubernetes API, and the kubelet
	PeerUDP: []int{8472},        // flannel's VXLAN between nodes
}

// rulesFor are the rules of a cluster's firewall. On the tailnet, SSH and the
// ports between the servers are not open to anyone; the ports of the servers
// to each other are not needed, since they talk over the tailnet. SSH is open
// only while servers are being put on the tailnet (bootstrap).
func rulesFor(c store.Cluster, bootstrap bool) FirewallRules {
	switch {
	case !c.Tailscale:
		return rules
	case bootstrap:
		return FirewallRules{Public: []int{22, 80, 443}}
	}
	return FirewallRules{Public: []int{80, 443}}
}

func onTailnet(host string) bool {
	a, err := netip.ParseAddr(host)
	return err == nil && netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// machinesOf lists the servers minikloud made for a cluster.
func (p *Provisioner) machinesOf(ctx context.Context, clusterID int64) ([]Machine, error) {
	nodes, err := p.store.CloudNodesOf(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	var ms []Machine
	for _, n := range nodes {
		cs, err := p.store.CloudServerOf(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		ms = append(ms, Machine{Name: n.Name, ID: cs.ProviderID, IP: n.Host, Size: cs.Size, Driver: cs.Driver, Location: cs.Location})
	}
	return ms, nil
}

// nodeNames picks the next free names for servers of a cluster.
func (p *Provisioner) nodeNames(ctx context.Context, cluster string, count int) ([]string, error) {
	nodes, err := p.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, n := range nodes {
		taken[n.Name] = true
	}
	base := cluster
	if len(base) > clusterNameLen {
		base = base[:clusterNameLen]
	}
	var names []string
	for i := 1; len(names) < count; i++ {
		if name := fmt.Sprintf("%s-%d", base, i); !taken[name] {
			names = append(names, name)
		}
	}
	return names, nil
}

// converge makes the servers of a cluster what d says: it creates those that
// are missing, and sets up k3s on every server that has none. It never deletes,
// so a server that is there but not wanted is left to a person.
func (p *Provisioner) converge(ctx context.Context, log io.Writer, c store.Cluster, d store.CloudDesired) error {
	// The cluster may have been changed since the job was made.
	if fresh, err := p.store.Cluster(ctx, c.ID); err == nil {
		c = fresh
	}
	prov, account, token, err := p.openWithToken(ctx, d.AccountID)
	if err != nil {
		return err
	}
	tsKey := ""
	if c.Tailscale {
		if tsKey, err = p.tailscaleKey(ctx); err != nil {
			return err
		}
	}
	have, err := p.machinesOf(ctx, c.ID)
	if err != nil {
		return err
	}
	driverName, err := p.driverName(account.Provider, have, c.Tailscale)
	if err != nil {
		return err
	}
	drv := p.driver(driverName, account, token, prov)

	if missing := d.Count - len(have); missing > 0 {
		fmt.Fprintf(log, "==> Creating %d %s server(s) in %s at %s\n", missing, d.Size, d.Location, account.Provider)
		names, err := p.nodeNames(ctx, c.Name, missing)
		if err != nil {
			return err
		}
		servers := have
		for _, name := range names {
			servers = append(servers, Machine{Name: name, Location: d.Location, Size: d.Size, Image: image, UserData: userData(p.nodes.PublicKey())})
		}
		// Each server becomes a node as soon as it runs. One that was made and
		// then could not be recorded is deleted again by the driver; one that
		// is a node is visible, and can be destroyed from the UI.
		record := func(ctx context.Context, m Machine) error {
			node, err := p.store.CreateNode(ctx, store.Node{Name: m.Name, Host: m.IP, Port: 22, Username: prov.SSHUser()})
			if err != nil {
				return fmt.Errorf("register %s: %w", m.Name, err)
			}
			if err := p.store.SetNodeCluster(ctx, node.ID, &c.ID); err != nil {
				_ = p.store.ForgetNode(ctx, node.ID)
				return err
			}
			if err := p.store.AddCloudServer(ctx, store.CloudServer{NodeID: node.ID, AccountID: account.ID, ProviderID: m.ID, Location: d.Location, Driver: driverName, Size: d.Size}); err != nil {
				_ = p.store.ForgetNode(ctx, node.ID)
				return err
			}
			return nil
		}
		if _, err := drv.Apply(ctx, Desired{Cluster: c.Name, Location: d.Location, Servers: servers, Rules: rulesFor(c, true), Created: record}, log); err != nil {
			return err
		}
	}

	// k3s goes on every server that has none, which includes one a failed
	// attempt left behind.
	nodes, err := p.store.CloudNodesOf(ctx, c.ID)
	if err != nil {
		return err
	}
	var todo []store.Node
	for _, n := range nodes {
		if n.K3sStatus == store.K3sNone || n.K3sStatus == store.K3sFailed || n.K3sStatus == "" {
			todo = append(todo, n)
		}
	}
	for _, n := range todo {
		fmt.Fprintf(log, "==> Waiting for SSH on %s\n", n.Name)
		if err := p.waitSSH(ctx, n.ID); err != nil {
			return fmt.Errorf("%s: %w", n.Name, err)
		}
		if !c.Tailscale || onTailnet(n.Host) {
			continue
		}
		// SSH is up at the public address: move the server to the tailnet,
		// and from here on reach it there.
		fmt.Fprintf(log, "==> Putting %s on the tailnet\n", n.Name)
		ip, err := p.nodes.JoinTailnet(ctx, n.ID, tsKey, log)
		if err != nil {
			return fmt.Errorf("join the tailnet on %s: %w", n.Name, err)
		}
		if err := p.store.SetNodeHost(ctx, n.ID, ip); err != nil {
			return fmt.Errorf("%s: %w", n.Name, err)
		}
	}
	if c.Tailscale {
		for _, n := range todo {
			fmt.Fprintf(log, "==> Reaching %s over the tailnet\n", n.Name)
			if err := p.waitSSH(ctx, n.ID); err != nil {
				return fmt.Errorf("%s is on the tailnet, but minikloud cannot reach it there: put the server minikloud runs on in the same tailnet (install.sh --tailscale-join KEY), and this is retried: %w", n.Name, err)
			}
		}
	}
	for _, n := range todo {
		fmt.Fprintf(log, "==> Installing k3s on %s\n", n.Name)
		if err := p.install(ctx, n.ID); err != nil {
			return fmt.Errorf("install k3s on %s: %w", n.Name, err)
		}
		fmt.Fprintf(log, "k3s is installed on %s\n", n.Name)
	}
	if c.Tailscale {
		// Every server is reachable on the tailnet: nothing needs SSH, or the
		// ports between the servers, from the internet any more.
		all, err := p.machinesOf(ctx, c.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(log, "==> Closing SSH to the internet\n")
		if _, err := drv.Apply(ctx, Desired{Cluster: c.Name, Location: d.Location, Servers: all, Rules: rulesFor(c, false)}, log); err != nil {
			return fmt.Errorf("close SSH to the internet: %w", err)
		}
	}
	return nil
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
	prov, account, token, err := p.openWithToken(ctx, cs.AccountID)
	if err != nil {
		return err
	}
	if err := p.writable(ctx, account.ID); err != nil {
		return err
	}
	if cs.Driver == DriverTerraform && p.tf == nil {
		return invalid("this server is managed with Terraform, and minikloud has none to run: install terraform or tofu")
	}

	// The cluster's other servers stay; with none left, the driver also
	// removes the cluster's firewall.
	d := Desired{Location: cs.Location, Rules: rules,
		Remove: []Machine{{Name: node.Name, ID: cs.ProviderID, IP: node.Host}}}
	if node.ClusterID != nil {
		if c, err := p.store.Cluster(ctx, *node.ClusterID); err == nil {
			d.Cluster = c.Name
			d.Rules = rulesFor(c, false)
			others, err := p.machinesOf(ctx, c.ID)
			if err != nil {
				return err
			}
			for _, m := range others {
				if m.ID != cs.ProviderID {
					d.Servers = append(d.Servers, m)
				}
			}
		}
	}
	res, applyErr := p.driver(cs.Driver, account, token, prov).Apply(ctx, d, io.Discard)
	for _, m := range res.Servers {
		if m.ID == cs.ProviderID {
			return applyErr // it is still there: the node stays too
		}
	}
	if err := p.store.ForgetNode(ctx, nodeID); err != nil {
		return err
	}
	if node.ClusterID != nil {
		// A server that was destroyed on purpose is not made again.
		_ = p.store.ShrinkCloudDesired(ctx, *node.ClusterID, len(d.Servers))
	}
	if applyErr != nil {
		return fmt.Errorf("the server is destroyed, but %w", applyErr)
	}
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

// Export returns the Terraform files that describe a cluster's servers, for
// someone to run themselves: the configuration minikloud runs, and a backend
// block for the state minikloud keeps. address is the URL of that state's
// endpoint. A cluster whose servers minikloud manages without Terraform has
// no state to hand over, and is refused.
func (p *Provisioner) Export(ctx context.Context, clusterID int64, address string) (map[string]string, error) {
	c, err := p.store.Cluster(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	servers, err := p.machinesOf(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, invalid("minikloud created no servers for this cluster, so there is nothing to export")
	}
	for _, m := range servers {
		if m.Driver != DriverTerraform {
			// Made through the provider's API: there is no state, so what is
			// handed over brings the servers into one.
			return p.exportNative(ctx, c)
		}
	}
	nodes, err := p.store.CloudNodesOf(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	cs, err := p.store.CloudServerOf(ctx, nodes[0].ID)
	if err != nil {
		return nil, err
	}
	account, err := p.store.CloudAccount(ctx, cs.AccountID)
	if err != nil {
		return nil, err
	}
	hcl, err := hclFor(account.Provider, Desired{Cluster: c.Name, Location: cs.Location, Servers: servers, Rules: rules})
	if err != nil {
		return nil, err
	}
	name := StateName(c.Name)
	backend := "terraform {\n  backend \"http\" {\n    address        = " + hclString(address) + "\n" +
		"    lock_address   = " + hclString(address+"/lock") + "\n" +
		"    unlock_address = " + hclString(address+"/lock") + "\n" +
		"    username       = \"minikloud\"\n    # The password is the token of the state: export TF_HTTP_PASSWORD=...\n  }\n}\n"
	return map[string]string{
		"main.tf":    hcl,
		"backend.tf": backend,
		"README.md": "# Terraform for the cluster " + c.Name + "\n\n" +
			"These files describe the servers minikloud made for this cluster, and the firewall between them.\n" +
			"minikloud runs this very configuration, against the state `" + name + "`, which it keeps. So you can run it too, and\n" +
			"minikloud and you share the state and its lock.\n\n" +
			"1. Get a token for the state: `POST /api/tfstates/" + name + "/token` (this replaces the one in use).\n" +
			"2. `export TF_HTTP_PASSWORD=<token>` and the provider's own credentials (`HCLOUD_TOKEN` for Hetzner).\n" +
			"3. `terraform init && terraform plan`. It should show no changes.\n\n" +
			"The servers ignore changes to user_data, image, ssh_keys and location, because Terraform would replace the\n" +
			"server, and its data with it. Adding or removing servers by hand is possible, but minikloud also keeps a record of\n" +
			"them and will not know: use minikloud to add or destroy servers.\n\n" +
			"To leave minikloud, copy the state (`terraform state pull`) to a backend of your own and change backend.tf.\n",
	}, nil
}

var tailscaleKeyRe = regexp.MustCompile(`^tskey-[A-Za-z0-9_-]{8,200}$`)

// ValidTailscaleKey says whether key looks like a Tailscale auth key.
func ValidTailscaleKey(key string) bool { return tailscaleKeyRe.MatchString(key) }

// SetTailscaleKey saves the auth key new servers join the tailnet with. An
// empty key removes it.
func (p *Provisioner) SetTailscaleKey(ctx context.Context, key string) error {
	if key == "" {
		return p.store.SetTailscaleKey(ctx, nil)
	}
	if !tailscaleKeyRe.MatchString(key) {
		return invalid("that is not a Tailscale auth key: it starts with tskey-auth-")
	}
	sealed, err := p.box.Seal([]byte(key))
	if err != nil {
		return err
	}
	return p.store.SetTailscaleKey(ctx, sealed)
}

// TailscaleConfigured says whether an auth key is saved.
func (p *Provisioner) TailscaleConfigured(ctx context.Context) (bool, error) {
	k, err := p.store.TailscaleKey(ctx)
	return k != nil, err
}

package cli

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func infraCommands(o *options) []*cobra.Command {
	return []*cobra.Command{
		clusterCmd(o), serversCmd(o), nodeCmd(o), sshKeyCmd(o), cloudCmd(o), tailscaleCmd(o), syncCmd(o), jobCmd(o), doctorCmd(o),
	}
}

// --- clusters ---

func clusterCmd(o *options) *cobra.Command {
	cl := &cobra.Command{Use: "cluster", Aliases: []string{"clusters"}, Short: "Clusters apps run on"}
	ls := &cobra.Command{
		Use: "ls", Short: "List clusters", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.clusters(c)
			if err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), list)
			}
			rows := [][]string{}
			for _, x := range list {
				kind := x.Kind
				if x.Tailscale {
					kind += "+tailscale"
				}
				rows = append(rows, []string{x.Name, kind, strconv.Itoa(x.NodeCount), fmt.Sprintf("%d servers, %d agents", x.Servers, x.Agents)})
			}
			table(cmd.OutOrStdout(), []string{"NAME", "KIND", "NODES", "K3S"}, rows)
			return nil
		},
	}
	var kubeconfig string
	newc := &cobra.Command{
		Use: "new <name>", Short: "Make a cluster (add nodes to it next), or register an existing one with --kubeconfig", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			body := map[string]any{"name": args[0]}
			if kubeconfig != "" {
				b, err := os.ReadFile(kubeconfig)
				if err != nil {
					return err
				}
				body["kind"], body["kubeconfig"] = "kubeconfig", string(b)
			}
			var made Cluster
			if err := c.Do("POST", "/api/clusters", body, &made); err != nil {
				return err
			}
			if kubeconfig != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Registered %s.\n", made.Name)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Made the cluster %s. Give it servers with `mk servers add %s --count 1`, or `mk node add`.\n", made.Name, made.Name)
			}
			return nil
		},
	}
	newc.Flags().StringVar(&kubeconfig, "kubeconfig", "", "register an existing cluster with this kubeconfig file")
	rm := &cobra.Command{
		Use: "rm <name>", Short: "Delete a cluster record", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.clusters(c)
			if err != nil {
				return err
			}
			x, err := pickCluster(list, args[0])
			if err != nil {
				return err
			}
			if err := typeName(o, "This deletes the cluster "+x.Name+" from minikloud.", x.Name); err != nil {
				return err
			}
			if err := c.Do("DELETE", fmt.Sprintf("/api/clusters/%d", x.ID), nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Deleted.")
			return nil
		},
	}
	kc := &cobra.Command{
		Use: "kubeconfig <name>", Short: "Print the cluster's kubeconfig", Args: cobra.ExactArgs(1),
		Example: "  mk cluster kubeconfig prod > ~/.kube/prod.yaml\n  KUBECONFIG=<(mk cluster kubeconfig prod) kubectl get nodes",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.clusters(c)
			if err != nil {
				return err
			}
			x, err := pickCluster(list, args[0])
			if err != nil {
				return err
			}
			var raw []byte
			if err := c.Do("GET", fmt.Sprintf("/api/clusters/%d/kubeconfig", x.ID), nil, &raw); err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(raw)
			return err
		},
	}

	type component struct {
		Name      string `json:"name"`
		Title     string `json:"title"`
		Optional  bool   `json:"optional"`
		Enabled   bool   `json:"enabled"`
		Version   string `json:"version"`
		Installed string `json:"installed"`
	}
	type platform struct {
		Components []component `json:"components"`
		Changes    int         `json:"changes"`
		Ready      bool        `json:"ready"`
	}
	getPlatform := func(c *Client, name string) (Cluster, platform, error) {
		list, err := o.clusters(c)
		if err != nil {
			return Cluster{}, platform{}, err
		}
		x, err := pickCluster(list, name)
		if err != nil {
			return Cluster{}, platform{}, err
		}
		var p platform
		return x, p, c.Do("GET", fmt.Sprintf("/api/clusters/%d/platform", x.ID), nil, &p)
	}
	addons := &cobra.Command{
		Use: "addons <cluster>", Short: "List the cluster's platform components and add-ons", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			_, p, err := getPlatform(c, args[0])
			if err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), p)
			}
			rows := [][]string{}
			for _, k := range p.Components {
				on := "on"
				if !k.Enabled {
					on = "off"
				}
				kind := "core"
				if k.Optional {
					kind = "add-on"
				}
				rows = append(rows, []string{k.Name, kind, on, dash(k.Installed)})
			}
			table(cmd.OutOrStdout(), []string{"NAME", "KIND", "", "INSTALLED"}, rows)
			if p.Changes > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "%d changes are waiting: run `mk cluster apply %s`.\n", p.Changes, args[0])
			}
			return nil
		},
	}
	setAddons := func(enable bool) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			x, p, err := getPlatform(c, args[0])
			if err != nil {
				return err
			}
			want := map[string]bool{}
			known := map[string]bool{}
			for _, k := range p.Components {
				if k.Optional {
					known[k.Name] = true
					if k.Enabled {
						want[k.Name] = true
					}
				}
			}
			for _, n := range args[1:] {
				if !known[n] {
					return fmt.Errorf("%q is not an add-on of %s (see `mk cluster addons %s`)", n, x.Name, x.Name)
				}
				if enable {
					want[n] = true
				} else {
					delete(want, n)
				}
			}
			list := []string{}
			for n := range want {
				list = append(list, n)
			}
			if err := c.Do("PUT", fmt.Sprintf("/api/clusters/%d/platform/addons", x.ID), map[string]any{"addons": list}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved. Install the change with `mk cluster apply %s`.\n", x.Name)
			return nil
		}
	}
	enable := &cobra.Command{Use: "enable <cluster> <addon>...", Short: "Turn add-ons on", Args: cobra.MinimumNArgs(2), RunE: setAddons(true)}
	disable := &cobra.Command{Use: "disable <cluster> <addon>...", Short: "Turn add-ons off", Args: cobra.MinimumNArgs(2), RunE: setAddons(false)}
	var noWait bool
	apply := &cobra.Command{
		Use: "apply <cluster>", Short: "Install the platform changes on the cluster", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.clusters(c)
			if err != nil {
				return err
			}
			x, err := pickCluster(list, args[0])
			if err != nil {
				return err
			}
			var job Job
			if err := c.Do("POST", fmt.Sprintf("/api/clusters/%d/platform/apply", x.ID), nil, &job); err != nil {
				return err
			}
			return finishJob(cmd, o, c, job, noWait, "Applying the platform to "+x.Name)
		},
	}
	apply.Flags().BoolVar(&noWait, "no-wait", false, "start it and return")
	cl.AddCommand(ls, newc, rm, kc, addons, enable, disable, apply)
	return cl
}

// --- cloud servers ---

type cloudAccount struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	ReadOnly bool   `json:"read_only"`
}

func (o *options) accounts(c *Client) ([]cloudAccount, error) {
	var list []cloudAccount
	return list, c.Do("GET", "/api/cloud/accounts", nil, &list)
}

func pickAccount(list []cloudAccount, name string) (cloudAccount, error) {
	if name == "" {
		switch len(list) {
		case 0:
			return cloudAccount{}, errors.New("no cloud account yet: add one with `mk cloud add <name> --provider hetzner`")
		case 1:
			return list[0], nil
		}
		var names []string
		for _, a := range list {
			names = append(names, a.Name)
		}
		return cloudAccount{}, fmt.Errorf("which account? use --account (%s)", strings.Join(names, ", "))
	}
	for _, a := range list {
		if a.Name == name {
			return a, nil
		}
	}
	return cloudAccount{}, fmt.Errorf("no cloud account named %q", name)
}

func serversCmd(o *options) *cobra.Command {
	var account, size, location string
	var count int
	var tailscale, noWait bool
	servers := &cobra.Command{Use: "servers", Short: "Cloud servers minikloud makes for a cluster"}
	add := &cobra.Command{
		Use:   "add <cluster>",
		Short: "Create servers at a cloud provider and put k3s on them",
		Long:  "Servers cost money from the moment they exist. See sizes and prices with `mk servers options`.",
		Example: `  mk servers add prod --count 3 --size cx22 --location fsn1
  mk servers add prod --count 1 --size cx22 --location fsn1 --tailscale`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if size == "" || location == "" {
				return errors.New("name the size and the location: see `mk servers options`")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.clusters(c)
			if err != nil {
				return err
			}
			x, err := pickCluster(list, args[0])
			if err != nil {
				return err
			}
			accts, err := o.accounts(c)
			if err != nil {
				return err
			}
			acct, err := pickAccount(accts, account)
			if err != nil {
				return err
			}
			if err := confirm(o, fmt.Sprintf("Create %d × %s in %s at %s? They cost money until destroyed.", count, size, location, acct.Name)); err != nil {
				return err
			}
			body := map[string]any{"account_id": acct.ID, "count": count, "size": size, "location": location, "tailscale": tailscale}
			var job Job
			if err := c.Do("POST", fmt.Sprintf("/api/clusters/%d/provision", x.ID), body, &job); err != nil {
				return err
			}
			return finishJob(cmd, o, c, job, noWait, "Creating servers for "+x.Name)
		},
	}
	add.Flags().StringVar(&account, "account", "", "cloud account (default: the only one)")
	add.Flags().IntVar(&count, "count", 1, "how many servers")
	add.Flags().StringVar(&size, "size", "", "server size")
	add.Flags().StringVar(&location, "location", "", "where")
	add.Flags().BoolVar(&tailscale, "tailscale", false, "put the servers on your tailnet (first servers of a cluster, Hetzner)")
	add.Flags().BoolVar(&noWait, "no-wait", false, "start it and return")

	opts := &cobra.Command{
		Use: "options", Short: "List the sizes and locations an account offers", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			accts, err := o.accounts(c)
			if err != nil {
				return err
			}
			acct, err := pickAccount(accts, account)
			if err != nil {
				return err
			}
			var v struct {
				Locations []struct{ Name, Description string } `json:"locations"`
				Sizes     []struct {
					Name       string  `json:"name"`
					CPUs       int     `json:"cpus"`
					MemoryGB   float64 `json:"memory_gb"`
					DiskGB     int     `json:"disk_gb"`
					Arch       string  `json:"arch"`
					MonthlyEUR string  `json:"monthly_eur"`
				} `json:"sizes"`
			}
			if err := c.Do("GET", fmt.Sprintf("/api/cloud/accounts/%d/options", acct.ID), nil, &v); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			w := cmd.OutOrStdout()
			rows := [][]string{}
			for _, s := range v.Sizes {
				price := ""
				if s.MonthlyEUR != "" {
					price = "€" + s.MonthlyEUR + "/mo"
				}
				rows = append(rows, []string{s.Name, strconv.Itoa(s.CPUs), fmt.Sprintf("%g GB", s.MemoryGB), fmt.Sprintf("%d GB", s.DiskGB), s.Arch, price})
			}
			table(w, []string{"SIZE", "CPUS", "MEMORY", "DISK", "ARCH", "PRICE"}, rows)
			fmt.Fprintln(w)
			rows = rows[:0]
			for _, l := range v.Locations {
				rows = append(rows, []string{l.Name, l.Description})
			}
			table(w, []string{"LOCATION", ""}, rows)
			return nil
		},
	}
	opts.Flags().StringVar(&account, "account", "", "cloud account (default: the only one)")
	servers.AddCommand(add, opts)
	return servers
}

func cloudCmd(o *options) *cobra.Command {
	cloud := &cobra.Command{Use: "cloud", Short: "Cloud provider accounts"}
	ls := &cobra.Command{
		Use: "ls", Short: "List cloud accounts", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.accounts(c)
			if err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), list)
			}
			rows := [][]string{}
			for _, a := range list {
				access := "read-write"
				if a.ReadOnly {
					access = "read-only"
				}
				rows = append(rows, []string{a.Name, a.Provider, access})
			}
			table(cmd.OutOrStdout(), []string{"NAME", "PROVIDER", "ACCESS"}, rows)
			return nil
		},
	}
	var provider, token string
	var readOnly bool
	add := &cobra.Command{
		Use: "add <name>", Short: "Add a cloud account", Args: cobra.ExactArgs(1),
		Example: "  mk cloud add hetzner-main --provider hetzner",
		RunE: func(cmd *cobra.Command, args []string) error {
			if provider == "" {
				return errors.New("name the provider: --provider hetzner or aws")
			}
			if token == "" {
				var err error
				if token, err = askSecret("API token (hidden): "); err != nil {
					return err
				}
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			if err := c.Do("POST", "/api/cloud/accounts", map[string]any{"name": args[0], "provider": provider, "token": token, "read_only": readOnly}, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Added.")
			return nil
		},
	}
	add.Flags().StringVar(&provider, "provider", "", "hetzner or aws")
	add.Flags().StringVar(&token, "token", "", "the provider's API token (default: ask)")
	add.Flags().BoolVar(&readOnly, "read-only", false, "never create, change or delete anything with this account")
	ro := &cobra.Command{
		Use: "read-only <name> on|off", Short: "Turn read-only on or off for a cloud account", Args: cobra.ExactArgs(2),
		Long: `With read-only on, minikloud creates, changes and deletes nothing at the
provider with this account, whatever its credentials allow.`,
		Example: "  mk cloud read-only aws-prod on",
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[1] != "on" && args[1] != "off" {
				return errors.New("say on or off")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.accounts(c)
			if err != nil {
				return err
			}
			a, err := pickAccount(list, args[0])
			if err != nil {
				return err
			}
			path := fmt.Sprintf("/api/cloud/accounts/%d", a.ID)
			on := args[1] == "on"
			if !on && a.ReadOnly {
				if err := confirm(o, "Let minikloud create, change and delete things in "+a.Name+"?"); err != nil {
					return err
				}
				path += "?confirm=" + a.Name
			}
			if err := c.Do("PATCH", path, map[string]bool{"read_only": on}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Read-only is %s for %s.\n", args[1], a.Name)
			return nil
		},
	}
	rm := &cobra.Command{
		Use: "rm <name>", Short: "Remove a cloud account", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.accounts(c)
			if err != nil {
				return err
			}
			a, err := pickAccount(list, args[0])
			if err != nil {
				return err
			}
			if err := confirm(o, "Remove the cloud account "+a.Name+"?"); err != nil {
				return err
			}
			if err := c.Do("DELETE", fmt.Sprintf("/api/cloud/accounts/%d", a.ID), nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed.")
			return nil
		},
	}
	cloud.AddCommand(ls, add, ro, rm)
	return cloud
}

func tailscaleCmd(o *options) *cobra.Command {
	ts := &cobra.Command{
		Use: "tailscale", Short: "The Tailscale auth key new cloud servers join the tailnet with",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var v map[string]any
			if err := c.Do("GET", "/api/tailscale", nil, &v); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			if v["configured"] == true {
				fmt.Fprintln(cmd.OutOrStdout(), "An auth key is saved.")
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "No auth key. Save one with `mk tailscale set-key`.")
			}
			return nil
		},
	}
	setKey := &cobra.Command{
		Use: "set-key [key]", Short: "Save the auth key (a reusable, tagged, ideally ephemeral one)", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := optionalArg(args)
			if key == "" {
				var err error
				if key, err = askSecret("auth key (hidden): "); err != nil {
					return err
				}
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			if err := c.Do("PUT", "/api/tailscale", map[string]string{"auth_key": key}, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Saved.")
			return nil
		},
	}
	rm := &cobra.Command{
		Use: "rm", Short: "Forget the auth key", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			if err := c.Do("DELETE", "/api/tailscale", nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed.")
			return nil
		},
	}
	ts.AddCommand(setKey, rm)
	return ts
}

// --- nodes ---

// Node is a node as the API shows it.
type Node struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	PublicHost string `json:"public_host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Status     string `json:"status"`
	LastError  string `json:"last_error"`
	ClusterID  *int64 `json:"cluster_id"`
	Cloud      bool   `json:"cloud"`
	K3s        struct {
		Role    string `json:"role"`
		Status  string `json:"status"`
		Version string `json:"version"`
	} `json:"k3s"`
	Warnings []string `json:"warnings"`
}

func (o *options) nodes(c *Client) ([]Node, error) {
	var list []Node
	return list, c.Do("GET", "/api/nodes", nil, &list)
}

func pickNode(list []Node, name string) (Node, error) {
	for _, n := range list {
		if n.Name == name {
			return n, nil
		}
	}
	return Node{}, fmt.Errorf("no node named %q", name)
}

func nodeCmd(o *options) *cobra.Command {
	node := &cobra.Command{Use: "node", Aliases: []string{"nodes"}, Short: "Servers minikloud manages over SSH"}
	ls := &cobra.Command{
		Use: "ls", Short: "List nodes", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			list, err := o.nodes(c)
			if err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), list)
			}
			cl, _ := o.clusters(c)
			names := map[int64]string{}
			for _, x := range cl {
				names[x.ID] = x.Name
			}
			rows := [][]string{}
			for _, n := range list {
				cn := "-"
				if n.ClusterID != nil {
					cn = dash(names[*n.ClusterID])
				}
				k3s := "-"
				if n.K3s.Status != "" && n.K3s.Status != "none" {
					k3s = n.K3s.Role + " " + n.K3s.Status
				}
				rows = append(rows, []string{n.Name, n.Host, n.Status, cn, k3s})
			}
			table(cmd.OutOrStdout(), []string{"NAME", "HOST", "STATUS", "CLUSTER", "K3S"}, rows)
			return nil
		},
	}
	var host, user, keyFile, clusterName string
	var port int
	var askPassword bool
	add := &cobra.Command{
		Use: "add <name>", Short: "Add a server you reach over SSH", Args: cobra.ExactArgs(1),
		Long: `Adds a server. By default minikloud uses its own SSH key: give the server's
password once (--ask-password) and minikloud installs the key and forgets the
password. Or give a private key of your own with --private-key.`,
		Example: "  mk node add web1 --host 203.0.113.7 --user root --ask-password --cluster prod",
		RunE: func(cmd *cobra.Command, args []string) error {
			if host == "" {
				return errors.New("--host is required")
			}
			body := map[string]any{"name": args[0], "host": host, "port": port, "username": user}
			switch {
			case keyFile != "":
				b, err := os.ReadFile(keyFile)
				if err != nil {
					return err
				}
				body["auth_method"], body["private_key"] = "private_key", string(b)
			case askPassword:
				pw, err := askSecret("server password (hidden, used once): ")
				if err != nil {
					return err
				}
				body["auth_method"], body["install_password"] = "minikloud_key", pw
			default:
				body["auth_method"] = "minikloud_key"
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			var made Node
			if err := c.Do("POST", "/api/nodes", body, &made); err != nil {
				return err
			}
			if clusterName != "" {
				cl, err := o.clusters(c)
				if err != nil {
					return err
				}
				x, err := pickCluster(cl, clusterName)
				if err != nil {
					return err
				}
				if err := c.Do("PUT", fmt.Sprintf("/api/nodes/%d/cluster", made.ID), map[string]any{"cluster_id": x.ID}, nil); err != nil {
					return err
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s (%s).\n", made.Name, made.Status)
			if made.Status != "online" && body["auth_method"] == "minikloud_key" && !askPassword {
				fmt.Fprintln(cmd.OutOrStdout(), "minikloud's key is not on the server yet: add `mk ssh-key`'s output to its authorized_keys, or use --ask-password.")
			}
			return nil
		},
	}
	add.Flags().StringVar(&host, "host", "", "address of the server")
	add.Flags().IntVar(&port, "port", 22, "SSH port")
	add.Flags().StringVar(&user, "user", "root", "SSH user")
	add.Flags().StringVar(&keyFile, "private-key", "", "use this private key file instead of minikloud's own key")
	add.Flags().BoolVar(&askPassword, "ask-password", false, "ask for the server's password once, to install minikloud's key")
	add.Flags().StringVar(&clusterName, "cluster", "", "put the node in this cluster")

	check := &cobra.Command{
		Use: "check <name>", Short: "Test the connection and read the server's facts", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			n, err := o.findNode(c, args[0])
			if err != nil {
				return err
			}
			var res Node
			if err := c.Do("POST", fmt.Sprintf("/api/nodes/%d/check", n.ID), nil, &res); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), res)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", res.Name, res.Status)
			if res.LastError != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", res.LastError)
			}
			for _, w := range res.Warnings {
				fmt.Fprintf(cmd.OutOrStdout(), "  warning: %s\n", w)
			}
			return nil
		},
	}
	rm := &cobra.Command{
		Use: "rm <name>", Short: "Forget a node (the server itself is not touched)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			n, err := o.findNode(c, args[0])
			if err != nil {
				return err
			}
			if n.Cloud {
				return fmt.Errorf("%s is a cloud server: use `mk node destroy %s`, or it keeps billing", n.Name, n.Name)
			}
			if err := confirm(o, "Forget the node "+n.Name+"?"); err != nil {
				return err
			}
			if err := c.Do("DELETE", fmt.Sprintf("/api/nodes/%d", n.ID), nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed.")
			return nil
		},
	}
	destroy := &cobra.Command{
		Use: "destroy <name>", Short: "Delete a cloud server at the provider", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			n, err := o.findNode(c, args[0])
			if err != nil {
				return err
			}
			if !n.Cloud {
				return fmt.Errorf("%s is not a cloud server: `mk node rm` forgets it", n.Name)
			}
			if err := typeName(o, "This deletes the server "+n.Name+" at the provider, with everything on it.", n.Name); err != nil {
				return err
			}
			if err := c.Do("POST", fmt.Sprintf("/api/nodes/%d/destroy", n.ID), nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Destroyed.")
			return nil
		},
	}
	assign := &cobra.Command{
		Use: "assign <node> <cluster|none>", Short: "Put a node in a cluster, or take it out", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			n, err := o.findNode(c, args[0])
			if err != nil {
				return err
			}
			var id any
			if args[1] != "none" {
				cl, err := o.clusters(c)
				if err != nil {
					return err
				}
				x, err := pickCluster(cl, args[1])
				if err != nil {
					return err
				}
				id = x.ID
			}
			if err := c.Do("PUT", fmt.Sprintf("/api/nodes/%d/cluster", n.ID), map[string]any{"cluster_id": id}, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Done.")
			return nil
		},
	}
	var noWait bool
	k3s := func(verb string) *cobra.Command {
		return &cobra.Command{
			Use: verb + "-k3s <name>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " k3s on a node", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := o.client()
				if err != nil {
					return err
				}
				n, err := o.findNode(c, args[0])
				if err != nil {
					return err
				}
				if verb == "uninstall" {
					if err := typeName(o, "This removes k3s from "+n.Name+", with the apps running on it.", n.Name); err != nil {
						return err
					}
				}
				var job Job
				if err := c.Do("POST", fmt.Sprintf("/api/nodes/%d/k3s/%s", n.ID, verb), nil, &job); err != nil {
					return err
				}
				return finishJob(cmd, o, c, job, noWait, strings.ToUpper(verb[:1])+verb[1:]+"ing k3s on "+n.Name)
			},
		}
	}
	install, uninstall := k3s("install"), k3s("uninstall")
	install.Flags().BoolVar(&noWait, "no-wait", false, "start it and return")
	uninstall.Flags().BoolVar(&noWait, "no-wait", false, "start it and return")
	sshc := &cobra.Command{
		Use:   "ssh <name>",
		Short: "Open a shell on a node, through minikloud",
		Long:  "Opens a shell as the node's SSH user, using minikloud's own login to the node: your machine needs no key for it.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isTTY(os.Stdin) || !isTTY(os.Stdout) {
				return errors.New("a shell needs a terminal")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			n, err := o.findNode(c, args[0])
			if err != nil {
				return err
			}
			code, err := c.session(fmt.Sprintf("/api/nodes/%d/terminal", n.ID), url.Values{}, true, true, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			if code > 0 {
				return exitError{code}
			}
			return nil
		},
	}
	node.AddCommand(ls, add, check, rm, destroy, assign, install, uninstall, sshc)
	return node
}

func (o *options) findNode(c *Client, name string) (Node, error) {
	list, err := o.nodes(c)
	if err != nil {
		return Node{}, err
	}
	return pickNode(list, name)
}

// --- Git sync, jobs, doctor ---

type syncItem struct {
	Kind    string `json:"kind"`
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
	Action  string `json:"action"`
	Error   string `json:"error"`
	Note    string `json:"note"`
	Applied bool   `json:"applied"`
}

type syncReport struct {
	Mode    string     `json:"mode"`
	Commit  string     `json:"commit"`
	Changed bool       `json:"changed"`
	Items   []syncItem `json:"items"`
	Skipped []string   `json:"skipped"`
	Error   string     `json:"error"`
}

func printSync(cmd *cobra.Command, o *options, r syncReport) error {
	if o.json {
		return printJSON(cmd.OutOrStdout(), r)
	}
	w := cmd.OutOrStdout()
	if r.Error != "" {
		fmt.Fprintf(w, "error: %s\n", r.Error)
	}
	if len(r.Items) == 0 && r.Error == "" {
		fmt.Fprintln(w, "Nothing to do: the repository and minikloud agree.")
	}
	rows := [][]string{}
	for _, it := range r.Items {
		what := it.Kind
		if it.Name != "" {
			what = it.Name
		}
		note := it.Note
		if it.Error != "" {
			note = "ERROR: " + it.Error
		}
		rows = append(rows, []string{it.Cluster, what, it.Action, note})
	}
	if len(rows) > 0 {
		table(w, []string{"CLUSTER", "ITEM", "ACTION", "NOTE"}, rows)
	}
	for _, s := range r.Skipped {
		fmt.Fprintf(w, "skipped: %s\n", s)
	}
	return nil
}

func syncCmd(o *options) *cobra.Command {
	sync := &cobra.Command{
		Use: "sync", Short: "Git sync: keep minikloud and a repository in step", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var v struct {
				Repo       string     `json:"repo"`
				Branch     string     `json:"branch"`
				Mode       string     `json:"mode"`
				Prune      bool       `json:"prune"`
				LastCommit string     `json:"last_commit"`
				LastRun    *timeValue `json:"last_run"`
				LastError  string     `json:"last_error"`
			}
			if err := c.Do("GET", "/api/git-sync", nil, &v); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			w := cmd.OutOrStdout()
			if v.Repo == "" || v.Mode == "" || v.Mode == "off" {
				fmt.Fprintln(w, "Git sync is off. Set it up in the web UI under Settings.")
				return nil
			}
			fmt.Fprintf(w, "repo     %s (%s)\nmode     %s\ncommit   %s\nlast run %s\n", v.Repo, v.Branch, v.Mode, dash(v.LastCommit), ago(v.LastRun))
			if v.LastError != "" {
				fmt.Fprintf(w, "error    %s\n", v.LastError)
			}
			return nil
		},
	}
	run := func(use, short, path string) *cobra.Command {
		return &cobra.Command{
			Use: use, Short: short, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				c, err := o.client()
				if err != nil {
					return err
				}
				var r syncReport
				err = c.Do("POST", path, nil, &r)
				var ae *APIError
				if err != nil && !(errors.As(err, &ae) && ae.Status == 409) {
					return err
				}
				if perr := printSync(cmd, o, r); perr != nil {
					return perr
				}
				return err
			},
		}
	}
	sync.AddCommand(
		run("plan", "Show what applying the repository would change", "/api/git-sync/plan"),
		run("apply", "Apply the repository to minikloud", "/api/git-sync/apply"),
		run("export", "Write minikloud's apps to the repository", "/api/git-sync/export"),
	)
	return sync
}

func jobCmd(o *options) *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use: "job <id>", Short: "Show a background job's log; -f follows it", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return errors.New("the id is a number, printed when a job starts")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			if follow {
				return c.Follow(cmd.OutOrStdout(), id)
			}
			var j Job
			if err := c.Do("GET", fmt.Sprintf("/api/jobs/%d", id), nil, &j); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), j)
			}
			fmt.Fprint(cmd.OutOrStdout(), j.Log)
			fmt.Fprintf(cmd.ErrOrStderr(), "-- %s %s\n", j.Kind, j.Status)
			if j.Error != "" {
				return errors.New(j.Error)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "wait for the job and print as it runs")
	return cmd
}

func doctorCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use: "doctor", Short: "Check the connection to minikloud and your login", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := cmd.OutOrStdout()
			c, err := o.client()
			if err != nil {
				fmt.Fprintf(w, "✗ config   %v\n", err)
				return errors.New("not ready")
			}
			fmt.Fprintf(w, "✓ config   %s\n", c.Base)
			if err := c.Do("GET", "/api/health", nil, nil); err != nil {
				fmt.Fprintf(w, "✗ server   %v\n", err)
				return errors.New("server unreachable")
			}
			fmt.Fprintln(w, "✓ server   reachable")
			var u userView
			if err := c.Do("GET", "/api/auth/me", nil, &u); err != nil {
				fmt.Fprintf(w, "✗ login    %v\n", err)
				return errors.New("not logged in")
			}
			fmt.Fprintf(w, "✓ login    %s\n", u.Username)
			var apps []App
			if err := c.Do("GET", "/api/apps", nil, &apps); err == nil {
				bad := 0
				for _, a := range apps {
					if a.Status != "deployed" && a.Status != "draft" {
						bad++
					}
				}
				fmt.Fprintf(w, "✓ apps     %d (%d not healthy)\n", len(apps), bad)
			}
			if list, err := o.nodes(c); err == nil {
				down := 0
				for _, n := range list {
					if n.Status != "online" {
						down++
					}
				}
				fmt.Fprintf(w, "✓ nodes    %d (%d not online)\n", len(list), down)
			}
			return nil
		},
	}
}

func sshKeyCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use: "ssh-key", Short: "Print minikloud's public SSH key, to add to a server's authorized_keys", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var v struct {
				PublicKey   string `json:"public_key"`
				Fingerprint string `json:"fingerprint"`
			}
			if err := c.Do("GET", "/api/ssh-key", nil, &v); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			fmt.Fprintln(cmd.OutOrStdout(), strings.TrimSpace(v.PublicKey))
			return nil
		},
	}
}

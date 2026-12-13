package cli

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/spf13/cobra"
)

// Environment is an environment as the API shows it.
type Environment struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ClusterID *int64 `json:"cluster_id"`
	Protected bool   `json:"protected"`
	Apps      int    `json:"apps"`
}

func envCommands(o *options) []*cobra.Command {
	env := &cobra.Command{
		Use:     "env",
		Aliases: []string{"environment"},
		Short:   "Environments: dev, staging, prod",
	}
	var clusterName string
	var protected bool
	ls := &cobra.Command{
		Use: "ls", Short: "List environments", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var envs []Environment
			if err := c.Do("GET", "/api/environments", nil, &envs); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), envs)
			}
			cl, _ := o.clusters(c)
			names := map[int64]string{}
			for _, x := range cl {
				names[x.ID] = x.Name
			}
			rows := [][]string{}
			for _, e := range envs {
				cn := "-"
				if e.ClusterID != nil {
					cn = dash(names[*e.ClusterID])
				}
				p := ""
				if e.Protected {
					p = "protected"
				}
				rows = append(rows, []string{e.Name, cn, strconv.Itoa(e.Apps), p})
			}
			table(cmd.OutOrStdout(), []string{"NAME", "CLUSTER", "APPS", ""}, rows)
			return nil
		},
	}
	add := &cobra.Command{
		Use: "new <name>", Aliases: []string{"add"}, Short: "Make an environment", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			body := map[string]any{"name": args[0], "protected": protected}
			if clusterName != "" {
				cl, err := o.clusters(c)
				if err != nil {
					return err
				}
				cluster, err := pickCluster(cl, clusterName)
				if err != nil {
					return err
				}
				body["cluster_id"] = cluster.ID
			}
			var e Environment
			if err := c.Do("POST", "/api/environments", body, &e); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Made the environment %s. Put an app in it with `mk env add-app <app> %s`.\n", e.Name, e.Name)
			return nil
		},
	}
	add.Flags().StringVar(&clusterName, "cluster", "", "the cluster its apps run on by default")
	add.Flags().BoolVar(&protected, "protected", false, "changes to its apps need the app name typed to confirm")

	rm := &cobra.Command{
		Use: "rm <name>", Short: "Delete an empty environment", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			e, err := o.environment(c, args[0])
			if err != nil {
				return err
			}
			if err := confirm(o, "Delete the environment "+e.Name+"?"); err != nil {
				return err
			}
			if err := c.Do("DELETE", fmt.Sprintf("/api/environments/%d", e.ID), nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Deleted.")
			return nil
		},
	}
	protect := &cobra.Command{
		Use: "protect <name>", Short: "Ask for confirmation before changing the environment's apps", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return o.setProtected(cmd, args[0], true) },
	}
	unprotect := &cobra.Command{
		Use: "unprotect <name>", Short: "Stop asking for confirmation", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return o.setProtected(cmd, args[0], false) },
	}
	var addCluster string
	addApp := &cobra.Command{
		Use:   "add-app <app> <env>",
		Short: "Run a copy of an app in an environment",
		Long:  "Makes a deployment of the app in the environment. Secrets and database passwords are not copied: the new one gets its own.",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, args[0])
			if err != nil {
				return err
			}
			body := map[string]any{"environment": args[1]}
			if addCluster != "" {
				cl, err := o.clusters(c)
				if err != nil {
					return err
				}
				cluster, err := pickCluster(cl, addCluster)
				if err != nil {
					return err
				}
				body["cluster_id"] = cluster.ID
			}
			var made App
			if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/environments", a.ID), body, &made); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Made %s in %s. Fill in its secrets, then `mk deploy %s`.\n", made.Name, args[1], made.Name)
			return nil
		},
	}
	addApp.Flags().StringVar(&addCluster, "cluster", "", "the cluster to run it on")
	env.AddCommand(ls, add, rm, protect, unprotect, addApp)
	return []*cobra.Command{env}
}

func (o *options) environment(c *Client, name string) (Environment, error) {
	var envs []Environment
	if err := c.Do("GET", "/api/environments", nil, &envs); err != nil {
		return Environment{}, err
	}
	for _, e := range envs {
		if e.Name == name {
			return e, nil
		}
	}
	return Environment{}, errors.New("no environment named " + name)
}

func (o *options) setProtected(cmd *cobra.Command, name string, on bool) error {
	c, err := o.client()
	if err != nil {
		return err
	}
	e, err := o.environment(c, name)
	if err != nil {
		return err
	}
	if err := c.Do("PATCH", fmt.Sprintf("/api/environments/%d", e.ID), map[string]any{"protected": on}, nil); err != nil {
		return err
	}
	if on {
		fmt.Fprintf(cmd.OutOrStdout(), "%s is protected.\n", name)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "%s is no longer protected.\n", name)
	}
	return nil
}

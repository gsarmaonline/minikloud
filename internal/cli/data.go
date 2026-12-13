package cli

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func dataCommands(o *options) []*cobra.Command {
	return []*cobra.Command{dbCmd(o), backupCmd(o), secretCmd(o)}
}

// attachments are the databases, caches and buckets an app declares.
func attachments(spec string) (map[string]string, []string) {
	var sp struct {
		Attachments map[string]struct {
			Engine string `yaml:"engine"`
		} `yaml:"attachments"`
	}
	_ = yaml.Unmarshal([]byte(spec), &sp)
	out := map[string]string{}
	var names []string
	for n, a := range sp.Attachments {
		out[n] = a.Engine
		names = append(names, n)
	}
	sort.Strings(names)
	return out, names
}

// pickAttachment takes the named one, or the only one the app has.
func pickAttachment(a App, name string) (string, error) {
	all, names := attachments(a.Spec)
	if name != "" {
		if _, ok := all[name]; !ok {
			return "", fmt.Errorf("%s has no database %q (it has: %s)", a.Name, name, dash(strings.Join(names, ", ")))
		}
		return name, nil
	}
	switch len(names) {
	case 0:
		return "", fmt.Errorf("%s has no database, cache or bucket", a.Name)
	case 1:
		return names[0], nil
	}
	return "", fmt.Errorf("which one? use --db (%s)", strings.Join(names, ", "))
}

func cell(s *string) string {
	if s == nil {
		return "NULL"
	}
	return strings.ReplaceAll(*s, "\n", `\n`)
}

func dbCmd(o *options) *cobra.Command {
	var name string
	var write bool
	db := &cobra.Command{Use: "db", Aliases: []string{"data"}, Short: "Look into an app's databases and run queries"}
	ls := &cobra.Command{
		Use: "ls [app]", Short: "List an app's databases, caches and buckets", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.fullApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			all, names := attachments(a.Spec)
			if o.json {
				return printJSON(cmd.OutOrStdout(), all)
			}
			rows := [][]string{}
			for _, n := range names {
				rows = append(rows, []string{n, all[n]})
			}
			if len(rows) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%s has no databases.\n", a.Name)
				return nil
			}
			table(cmd.OutOrStdout(), []string{"NAME", "ENGINE"}, rows)
			return nil
		},
	}
	query := &cobra.Command{
		Use:   "query [app] <sql>",
		Short: "Run SQL in an app's Postgres (read only unless --write)",
		Example: `  mk db query "select count(*) from users"
  mk db query shop --db main "select * from orders limit 5"
  mk db query --write "update users set plan='pro' where id=1"`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, sql := "", args[len(args)-1]
			if len(args) == 2 {
				ref = args[0]
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.fullApp(c, ref)
			if err != nil {
				return err
			}
			att, err := pickAttachment(a, name)
			if err != nil {
				return err
			}
			if write {
				if err := confirm(o, fmt.Sprintf("Run this write on %s/%s?", a.Name, att)); err != nil {
					return err
				}
			}
			var res struct {
				Columns   []string    `json:"columns"`
				Rows      [][]*string `json:"rows"`
				Truncated bool        `json:"truncated"`
				Text      string      `json:"text"`
				Millis    int64       `json:"ms"`
				Error     string      `json:"error"`
			}
			path := fmt.Sprintf("/api/apps/%d/data/%s/query", a.ID, url.PathEscape(att))
			if err := c.Do("POST", path, map[string]any{"sql": sql, "write": write}, &res); err != nil {
				return err
			}
			if res.Error != "" {
				return errors.New(res.Error)
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), res)
			}
			w := cmd.OutOrStdout()
			if len(res.Columns) == 0 {
				if res.Text != "" {
					fmt.Fprintln(w, strings.TrimRight(res.Text, "\n"))
				} else {
					fmt.Fprintln(w, "OK")
				}
				return nil
			}
			rows := make([][]string, 0, len(res.Rows))
			for _, r := range res.Rows {
				row := make([]string, len(r))
				for i, v := range r {
					row[i] = cell(v)
				}
				rows = append(rows, row)
			}
			table(w, res.Columns, rows)
			more := ""
			if res.Truncated {
				more = ", more rows not shown"
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "(%d row%s%s, %d ms)\n", len(rows), map[bool]string{true: "", false: "s"}[len(rows) == 1], more, res.Millis)
			return nil
		},
	}
	query.Flags().StringVar(&name, "db", "", "which database, when the app has several")
	query.Flags().BoolVar(&write, "write", false, "allow a statement that changes data")

	var limit int
	show := &cobra.Command{
		Use:   "show [app] [table]",
		Short: "List tables (Postgres), keys (Redis) or objects (buckets), or read one table",
		Long: `With one argument, it is an app if one has that name, and otherwise a table, key
or folder of the app from -a or the .minikloud file. With two, app then table.`,
		Example: `  mk db show shop --db main
  mk db show shop users --limit 20
  mk db show users                # in a linked directory`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			ref, tbl := "", ""
			switch len(args) {
			case 2:
				ref, tbl = args[0], args[1]
			case 1:
				var apps []App
				if err := c.Do("GET", "/api/apps", nil, &apps); err != nil {
					return err
				}
				ref, tbl = "", args[0]
				for _, a := range apps {
					if a.Name == args[0] || a.Base == args[0] {
						ref, tbl = args[0], ""
						break
					}
				}
			}
			a, err := o.fullApp(c, ref)
			if err != nil {
				return err
			}
			att, err := pickAttachment(a, name)
			if err != nil {
				return err
			}
			q := url.Values{}
			if tbl != "" {
				all, _ := attachments(a.Spec)
				switch all[att] {
				case "postgres":
					if !strings.Contains(tbl, ".") {
						tbl = "public." + tbl
					}
					q.Set("table", tbl)
				case "redis":
					q.Set("key", tbl)
				default:
					q.Set("prefix", tbl)
				}
			}
			if limit > 0 {
				q.Set("limit", strconv.Itoa(limit))
			}
			var v struct {
				Engine string `json:"engine"`
				Tables []struct {
					Schema string `json:"schema"`
					Name   string `json:"name"`
					Rows   int64  `json:"rows"`
					Bytes  int64  `json:"bytes"`
				} `json:"tables"`
				Columns []string    `json:"columns"`
				Rows    [][]*string `json:"rows"`
				HasMore bool        `json:"has_more"`
				Keys    []string    `json:"keys"`
				Key     *struct {
					Key   string `json:"key"`
					Type  string `json:"type"`
					TTL   int64  `json:"ttl"`
					Value any    `json:"value"`
				} `json:"key"`
				Objects []struct {
					Name string `json:"name"`
					Dir  bool   `json:"dir"`
					Size int64  `json:"size"`
				} `json:"objects"`
				Error string `json:"error"`
			}
			path := fmt.Sprintf("/api/apps/%d/data/%s?%s", a.ID, url.PathEscape(att), q.Encode())
			if err := c.Do("GET", path, nil, &v); err != nil {
				return err
			}
			if v.Error != "" {
				return errors.New(v.Error)
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			w := cmd.OutOrStdout()
			switch {
			case len(v.Columns) > 0:
				rows := [][]string{}
				for _, r := range v.Rows {
					row := make([]string, len(r))
					for i, x := range r {
						row[i] = cell(x)
					}
					rows = append(rows, row)
				}
				table(w, v.Columns, rows)
				if v.HasMore {
					fmt.Fprintln(cmd.ErrOrStderr(), "(more rows: raise --limit, or use `mk db query`)")
				}
			case len(v.Tables) > 0:
				rows := [][]string{}
				for _, t := range v.Tables {
					n := t.Name
					if t.Schema != "" && t.Schema != "public" {
						n = t.Schema + "." + n
					}
					rows = append(rows, []string{n, strconv.FormatInt(t.Rows, 10), humanBytes(t.Bytes)})
				}
				table(w, []string{"TABLE", "ROWS", "SIZE"}, rows)
			case v.Key != nil:
				ttl := "no expiry"
				if v.Key.TTL >= 0 {
					ttl = fmt.Sprintf("expires in %ds", v.Key.TTL)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "%s (%s, %s)\n", v.Key.Key, v.Key.Type, ttl)
				if str, ok := v.Key.Value.(string); ok {
					fmt.Fprintln(w, str)
				} else {
					_ = printJSON(w, v.Key.Value)
				}
			case len(v.Keys) > 0:
				for _, k := range v.Keys {
					fmt.Fprintln(w, k)
				}
			case len(v.Objects) > 0:
				rows := [][]string{}
				for _, ob := range v.Objects {
					n := ob.Name
					if ob.Dir {
						n += "/"
					}
					rows = append(rows, []string{n, humanBytes(ob.Size)})
				}
				table(w, []string{"NAME", "SIZE"}, rows)
			default:
				fmt.Fprintln(w, "Nothing there.")
			}
			return nil
		},
	}
	show.Flags().StringVar(&name, "db", "", "which database, when the app has several")
	show.Flags().IntVar(&limit, "limit", 0, "rows to read")
	db.AddCommand(ls, query, show)
	return db
}

func humanBytes(n int64) string {
	const k = 1024
	if n < k {
		return fmt.Sprintf("%d B", n)
	}
	f, unit := float64(n), "KB"
	f /= k
	for _, u := range []string{"MB", "GB", "TB"} {
		if f < k {
			break
		}
		f /= k
		unit = u
	}
	return fmt.Sprintf("%.1f %s", f, unit)
}

func backupCmd(o *options) *cobra.Command {
	var name string
	var noWait bool
	backup := &cobra.Command{
		Use:   "backup [app]",
		Short: "Back up an app's database now; `backup ls` and `backup restore`",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.fullApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			att, err := pickAttachment(a, name)
			if err != nil {
				return err
			}
			var job Job
			if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/backups", a.ID), map[string]string{"attachment": att}, &job); err != nil {
				return err
			}
			return finishJob(cmd, o, c, job, noWait, fmt.Sprintf("Backing up %s/%s", a.Name, att))
		},
	}
	backup.Flags().StringVar(&name, "db", "", "which database, when the app has several")
	backup.Flags().BoolVar(&noWait, "no-wait", false, "start the backup and return")

	type check struct {
		Attachment string    `json:"attachment"`
		File       string    `json:"file"`
		Source     string    `json:"source"`
		Status     string    `json:"status"`
		Detail     string    `json:"detail"`
		CheckedAt  time.Time `json:"checked_at"`
	}
	ls := &cobra.Command{
		Use: "ls [app]", Short: "List backups, warnings about them, and the last restore tests", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			var v struct {
				Backups []struct {
					Attachment string    `json:"attachment"`
					Name       string    `json:"name"`
					Size       int64     `json:"size"`
					TakenAt    time.Time `json:"taken_at"`
					Local      bool      `json:"local"`
					Offsite    bool      `json:"offsite"`
				} `json:"backups"`
				Warnings []string `json:"warnings"`
				Checks   []check  `json:"checks"`
				Error    string   `json:"error"`
			}
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/backups", a.ID), nil, &v); err != nil {
				return err
			}
			if v.Error != "" {
				return errors.New(v.Error)
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			w := cmd.OutOrStdout()
			for _, m := range v.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", m)
			}
			rows := [][]string{}
			for _, b := range v.Backups {
				where := []string{}
				if b.Local {
					where = append(where, "cluster")
				}
				if b.Offsite {
					where = append(where, "offsite")
				}
				rows = append(rows, []string{b.Attachment, b.Name, humanBytes(b.Size), ago(&b.TakenAt), strings.Join(where, "+")})
			}
			if len(rows) == 0 {
				fmt.Fprintln(w, "No backups yet.")
			} else {
				table(w, []string{"DATABASE", "FILE", "SIZE", "TAKEN", "WHERE"}, rows)
			}
			if len(v.Checks) > 0 {
				fmt.Fprintln(w)
				rows = rows[:0]
				for _, k := range v.Checks {
					rows = append(rows, []string{k.Attachment, k.Status, k.File, k.Source, ago(&k.CheckedAt), k.Detail})
				}
				table(w, []string{"DATABASE", "RESTORE TEST", "FILE", "COPY", "WHEN", "DETAIL"}, rows)
			}
			return nil
		},
	}
	var fileName string
	var offsite bool
	verify := &cobra.Command{
		Use:   "verify [app]",
		Short: "Test that a backup restores, in a scratch database",
		Long: `Restores the newest backup (or --file) into a scratch Postgres or Redis that is
thrown away, and reads the data back. Nothing of the app's data is touched. With
--offsite the copy tested is the one in the bucket, which also proves it can be
fetched and decrypted. minikloud runs this by itself every week.`,
		Example: "  mk backup verify shop --db main --offsite",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.fullApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			att, err := pickAttachment(a, name)
			if err != nil {
				return err
			}
			var job Job
			body := map[string]any{"attachment": att, "file": fileName, "offsite": offsite}
			if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/backups/verify", a.ID), body, &job); err != nil {
				return err
			}
			if err := finishJob(cmd, o, c, job, noWait, fmt.Sprintf("Testing the restore of %s/%s", a.Name, att)); err != nil {
				return err
			}
			return nil
		},
	}
	verify.Flags().StringVar(&name, "db", "", "which database, when the app has several")
	verify.Flags().StringVar(&fileName, "file", "", "the backup to test (default: the newest)")
	verify.Flags().BoolVar(&offsite, "offsite", false, "test the copy in the bucket instead of the one on the cluster")
	verify.Flags().BoolVar(&noWait, "no-wait", false, "start the test and return")
	restore := &cobra.Command{
		Use:   "restore [app] <file>",
		Short: "Replace a database with a backup (the file is in `mk backup ls`)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, file := "", args[len(args)-1]
			if len(args) == 2 {
				ref = args[0]
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.fullApp(c, ref)
			if err != nil {
				return err
			}
			att, err := pickAttachment(a, name)
			if err != nil {
				return err
			}
			if err := typeName(o, fmt.Sprintf("This replaces the data of %s/%s with the backup %s.", a.Name, att, file), a.Name); err != nil {
				return err
			}
			q := "?confirm=" + url.QueryEscape(a.Name)
			var job Job
			body := map[string]string{"attachment": att, "file": file}
			if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/backups/restore%s", a.ID, q), body, &job); err != nil {
				return err
			}
			return finishJob(cmd, o, c, job, noWait, fmt.Sprintf("Restoring %s/%s", a.Name, att))
		},
	}
	restore.Flags().StringVar(&name, "db", "", "which database, when the app has several")
	restore.Flags().BoolVar(&noWait, "no-wait", false, "start the restore and return")
	backup.AddCommand(ls, restore, verify)
	return backup
}

func secretCmd(o *options) *cobra.Command {
	secret := &cobra.Command{
		Use:   "secret",
		Short: "The secret manager: values apps refer to as secret://name",
	}
	ls := &cobra.Command{
		Use: "ls", Short: "List secret names (values are never shown)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var v struct {
				Kind    string   `json:"kind"`
				Secrets []string `json:"secrets"`
				Error   string   `json:"error"`
			}
			if err := c.Do("GET", "/api/secrets", nil, &v); err != nil {
				return err
			}
			if v.Error != "" {
				return errors.New(v.Error)
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			for _, n := range v.Secrets {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			if len(v.Secrets) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No secrets yet. Add one with `mk secret set prod/db-password`.")
			}
			return nil
		},
	}
	set := &cobra.Command{
		Use:   "set <name> [value]",
		Short: "Save a secret; without a value, ask for it (or read stdin)",
		Example: `  mk secret set prod/db-password
  echo -n "$TOKEN" | mk secret set ci/token`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			value := ""
			if len(args) == 2 {
				value = args[1]
			} else {
				var err error
				if value, err = askSecret("value (hidden): "); err != nil {
					return err
				}
			}
			if value == "" {
				return errors.New("a secret needs a value")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			if err := c.Do("PUT", "/api/secrets/"+args[0], map[string]string{"value": value}, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved. Use it in a spec as secret://%s\n", args[0])
			return nil
		},
	}
	rm := &cobra.Command{
		Use: "rm <name>", Short: "Delete a secret", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirm(o, "Delete the secret "+args[0]+"? Apps that use it fail their next deploy."); err != nil {
				return err
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			if err := c.Do("DELETE", "/api/secrets/"+args[0], nil, nil); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Deleted.")
			return nil
		},
	}
	secret.AddCommand(ls, set, rm)
	return secret
}

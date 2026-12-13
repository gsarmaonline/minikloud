package cli

import (
	"errors"
	"fmt"
	"net/http/cookiejar"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type userView struct {
	Username string `json:"username"`
}

type tokenView struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	Token      string     `json:"token"`
}

func authCommands(o *options) []*cobra.Command {
	var user, password string
	var withToken bool
	login := &cobra.Command{
		Use:   "login [url]",
		Short: "Sign in and save an API token",
		Long: `Sign in to a minikloud. mk asks for your username and password once, makes
an API token with them, saves the token, and forgets the password.

For CI, skip the prompt: mk login <url> --token mk_...   (or set MK_URL and MK_TOKEN).`,
		Example: "  mk login https://minikloud.example.com\n  mk login localhost:8080     # through an SSH tunnel",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := optionalArg(args)
			if target == "" {
				target = o.cfg.URL
			}
			if target == "" {
				var err error
				if target, err = ask("minikloud address: "); err != nil {
					return err
				}
			}
			base, err := normalizeURL(target)
			if err != nil {
				return err
			}

			tok := o.token
			if tok == "" {
				tok = os.Getenv("MK_TOKEN")
			}
			if tok == "" && withToken {
				if tok, err = askSecret("API token: "); err != nil {
					return err
				}
			}
			if tok != "" {
				c := newClient(base, strings.TrimSpace(tok))
				var u userView
				if err := c.Do("GET", "/api/auth/me", nil, &u); err != nil {
					return err
				}
				if err := saveConfig(Config{URL: base, Token: c.Token}); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Logged in to %s as %s.\n", base, u.Username)
				return nil
			}

			if user == "" {
				if user, err = ask("username [admin]: "); err != nil {
					return err
				}
				if user == "" {
					user = "admin"
				}
			}
			if password == "" {
				password = os.Getenv("MK_PASSWORD")
			}
			if password == "" {
				if password, err = askSecret("password: "); err != nil {
					return err
				}
			}
			c := newClient(base, "")
			jar, _ := cookiejar.New(nil)
			c.HTTP.Jar = jar
			if err := c.Do("POST", "/api/auth/login", map[string]string{"username": user, "password": password}, nil); err != nil {
				return err
			}
			host, _ := os.Hostname()
			var made tokenView
			if err := c.Do("POST", "/api/tokens", map[string]string{"name": "mk on " + dash(host)}, &made); err != nil {
				return err
			}
			_ = c.Do("POST", "/api/auth/logout", nil, nil)
			if err := saveConfig(Config{URL: base, Token: made.Token}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged in to %s as %s.\n", base, user)
			return nil
		},
	}
	login.Flags().StringVarP(&user, "user", "u", "", "username")
	login.Flags().StringVar(&password, "password", "", "password (prefer the prompt or $MK_PASSWORD)")
	login.Flags().BoolVar(&withToken, "with-token", false, "read an API token from the prompt or stdin instead of a password")

	logout := &cobra.Command{
		Use:   "logout",
		Short: "Forget the saved login and revoke its token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.cfg.Token == "" {
				fmt.Fprintln(cmd.OutOrStdout(), "Not logged in.")
				return nil
			}
			// Revoke the saved token on the server, if it still can.
			if c, err := o.client(); err == nil && o.token == "" {
				var list []tokenView
				if c.Do("GET", "/api/tokens", nil, &list) == nil {
					host, _ := os.Hostname()
					for i := len(list) - 1; i >= 0; i-- {
						if list[i].Name == "mk on "+dash(host) {
							_ = c.Do("DELETE", fmt.Sprintf("/api/tokens/%d", list[i].ID), nil, nil)
							break
						}
					}
				}
			}
			if err := saveConfig(Config{URL: o.cfg.URL}); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Logged out.")
			return nil
		},
	}

	whoami := &cobra.Command{
		Use:   "whoami",
		Short: "Show who you are logged in as",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var u userView
			if err := c.Do("GET", "/api/auth/me", nil, &u); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), map[string]string{"user": u.Username, "url": c.Base})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s at %s\n", u.Username, c.Base)
			return nil
		},
	}

	tokenCmd := &cobra.Command{Use: "token", Short: "Manage API tokens (for CI)"}
	tokenCmd.AddCommand(
		&cobra.Command{
			Use: "ls", Short: "List your API tokens", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				c, err := o.client()
				if err != nil {
					return err
				}
				var list []tokenView
				if err := c.Do("GET", "/api/tokens", nil, &list); err != nil {
					return err
				}
				if o.json {
					return printJSON(cmd.OutOrStdout(), list)
				}
				rows := [][]string{}
				for _, t := range list {
					rows = append(rows, []string{strconv.FormatInt(t.ID, 10), t.Name, ago(&t.CreatedAt), ago(t.LastUsedAt)})
				}
				table(cmd.OutOrStdout(), []string{"ID", "NAME", "CREATED", "LAST USED"}, rows)
				return nil
			},
		},
		&cobra.Command{
			Use: "new <name>", Short: "Make an API token; it is shown once", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := o.client()
				if err != nil {
					return err
				}
				var made tokenView
				if err := c.Do("POST", "/api/tokens", map[string]string{"name": args[0]}, &made); err != nil {
					return err
				}
				if o.json {
					return printJSON(cmd.OutOrStdout(), made)
				}
				fmt.Fprintln(cmd.OutOrStdout(), made.Token)
				fmt.Fprintln(cmd.ErrOrStderr(), "Keep it: it is not shown again. Use it as MK_TOKEN.")
				return nil
			},
		},
		&cobra.Command{
			Use: "rm <id>", Short: "Revoke an API token", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				id, err := strconv.ParseInt(args[0], 10, 64)
				if err != nil {
					return errors.New("the id is the number `mk token ls` shows")
				}
				c, err := o.client()
				if err != nil {
					return err
				}
				if err := c.Do("DELETE", fmt.Sprintf("/api/tokens/%d", id), nil, nil); err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Revoked.")
				return nil
			},
		},
	)
	return []*cobra.Command{login, logout, whoami, tokenCmd}
}

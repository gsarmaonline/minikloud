package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// options are the flags every command shares.
type options struct {
	url   string
	token string
	app   string
	env   string
	json  bool
	yes   bool

	cfg Config
}

// client builds the API client from flags, environment and saved login.
func (o *options) client() (*Client, error) {
	u, t := o.cfg.URL, o.cfg.Token
	if v := os.Getenv("MK_URL"); v != "" {
		u = v
	}
	if v := os.Getenv("MK_TOKEN"); v != "" {
		t = v
	}
	if o.url != "" {
		u = o.url
	}
	if o.token != "" {
		t = o.token
	}
	base, err := normalizeURL(u)
	if err != nil {
		return nil, err
	}
	if t == "" {
		return nil, errors.New("not logged in: run `mk login`")
	}
	return newClient(base, t), nil
}

// Execute runs mk.
func Execute(version string) int {
	o := &options{cfg: loadConfig()}
	root := newRoot(o, version)
	if err := root.ExecuteContext(context.Background()); err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			return ee.code // the remote command's own status; it said what it had to
		}
		fmt.Fprintln(os.Stderr, "mk:", err)
		return 1
	}
	return 0
}

func newRoot(o *options, version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "mk",
		Short: "Deploy and run apps on your minikloud",
		Long: `mk is the command line for minikloud.

  mk login https://minikloud.example.com
  mk new web --image nginx --port 80
  mk deploy web
  mk logs web -f

An app is named by its argument, by -a, or by the .minikloud file in the
current directory (mk link <app>).`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	f := root.PersistentFlags()
	f.StringVar(&o.url, "url", "", "minikloud address (default: the one you logged in to; $MK_URL)")
	f.StringVar(&o.token, "token", "", "API token (default: the saved one; $MK_TOKEN)")
	f.StringVarP(&o.app, "app", "a", "", "the app, when it is not an argument")
	f.StringVarP(&o.env, "env", "e", "", "the environment, to tell apart an app's deployments")
	f.BoolVar(&o.json, "json", false, "print JSON")
	f.BoolVarP(&o.yes, "yes", "y", false, "do not ask for confirmation")

	root.AddCommand(authCommands(o)...)
	root.AddCommand(appCommands(o)...)
	root.AddCommand(envCommands(o)...)
	root.AddCommand(dataCommands(o)...)
	root.AddCommand(infraCommands(o)...)
	return root
}

// --- finding the app ---

// link is the .minikloud file: which app a directory belongs to.
type link struct {
	App string `yaml:"app"`
	Env string `yaml:"env,omitempty"`
}

const linkFile = ".minikloud"

// findLink looks for .minikloud in the current directory and its parents.
func findLink() (link, bool) {
	dir, err := os.Getwd()
	if err != nil {
		return link{}, false
	}
	for {
		if b, err := os.ReadFile(filepath.Join(dir, linkFile)); err == nil {
			var l link
			if yaml.Unmarshal(b, &l) == nil && l.App != "" {
				return l, true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return link{}, false
		}
		dir = parent
	}
}

// App is an app as the API shows it.
type App struct {
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	ClusterID   int64        `json:"cluster_id"`
	ClusterName string       `json:"cluster_name"`
	Environment string       `json:"environment"`
	Base        string       `json:"base"`
	Protected   bool         `json:"protected"`
	Status      string       `json:"status"`
	DeployedAt  *timeValue   `json:"deployed_at"`
	Spec        string       `json:"spec"`
	ManagedBy   string       `json:"managed_by"`
	GitCommit   string       `json:"git_commit"`
	URLs        []string     `json:"urls"`
	Problem     string       `json:"problem"`
	LastJobID   *int64       `json:"last_job_id"`
	Services    []AppService `json:"services"`
	Warnings    []string     `json:"warnings"`
}

// AppService is a process of an app.
type AppService struct {
	Name      string `json:"name"`
	Replicas  int    `json:"replicas"`
	Size      string `json:"size"`
	Scheduled bool   `json:"scheduled"`
}

// resolveApp finds the app a command is about. ref is the positional
// argument, if the command has one.
func (o *options) resolveApp(c *Client, ref string) (App, error) {
	env := o.env
	if ref == "" {
		ref = o.app
	}
	if l, ok := findLink(); ok {
		if ref == "" {
			ref = l.App
			if env == "" {
				env = l.Env
			}
		} else if ref == l.App && env == "" {
			env = l.Env
		}
	}
	if ref == "" {
		return App{}, errors.New("which app? name it, use -a, or run `mk link <app>` in this directory")
	}
	var apps []App
	if err := c.Do("GET", "/api/apps", nil, &apps); err != nil {
		return App{}, err
	}
	a, err := pickApp(apps, ref, env)
	if err != nil {
		return App{}, err
	}
	// The list is light: the spec, URLs and processes come with the app.
	var full App
	if err := c.Do("GET", fmt.Sprintf("/api/apps/%d", a.ID), nil, &full); err != nil {
		return App{}, err
	}
	return full, nil
}

func pickApp(apps []App, ref, env string) (App, error) {
	for _, a := range apps {
		if a.Name == ref && (env == "" || a.Environment == env || a.Environment == "") {
			return a, nil
		}
	}
	var matches []App
	for _, a := range apps {
		if a.Base == ref && (env == "" || a.Environment == env) {
			matches = append(matches, a)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		var names []string
		for _, a := range apps {
			names = append(names, a.Name)
		}
		sort.Strings(names)
		if env != "" {
			return App{}, fmt.Errorf("no app %q in the environment %q", ref, env)
		}
		hint := ""
		if len(names) > 0 {
			hint = " (apps: " + strings.Join(names, ", ") + ")"
		}
		return App{}, fmt.Errorf("no app named %q%s", ref, hint)
	}
	var envs []string
	for _, a := range matches {
		envs = append(envs, a.Environment)
	}
	return App{}, fmt.Errorf("%q runs in several environments (%s): choose one with -e", ref, strings.Join(envs, ", "))
}

// confirmQuery is the ?confirm= a protected app wants. It asks the person to
// type the name, unless -y.
func (o *options) confirmQuery(a App, what string) (string, error) {
	if !a.Protected {
		return "", nil
	}
	if err := typeName(o, fmt.Sprintf("%s is in the protected environment %s, and you are about to %s.", a.Name, a.Environment, what), a.Name); err != nil {
		return "", err
	}
	return "?confirm=" + a.Name, nil
}

// optionalArg is the one positional argument, or "".
func optionalArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

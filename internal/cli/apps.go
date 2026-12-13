package cli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var appNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)

func appCommands(o *options) []*cobra.Command {
	return []*cobra.Command{
		lsCmd(o), newCmd(o), linkCmd(o), deployCmd(o), statusCmd(o), logsCmd(o), openCmd(o),
		execCmd(o), scaleCmd(o), rollbackCmd(o), promoteCmd(o), rmCmd(o), releasesCmd(o), specCmd(o), configCmd(o), hookCmd(o),
	}
}

// processes summarises an app's services, like "web×2 worker×1".
func processes(a App) string {
	var parts []string
	for _, s := range a.Services {
		parts = append(parts, fmt.Sprintf("%s×%d", s.Name, s.Replicas))
	}
	return strings.Join(parts, " ")
}

// withDetails reads each app in full, a few at a time.
func withDetails(c *Client, apps []App) []App {
	out := make([]App, len(apps))
	copy(out, apps)
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			var full App
			if c.Do("GET", fmt.Sprintf("/api/apps/%d", out[i].ID), nil, &full) == nil {
				out[i] = full
			}
		}(i)
	}
	wg.Wait()
	return out
}

func lsCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list", "apps"},
		Short:   "List apps",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var apps []App
			if err := c.Do("GET", "/api/apps", nil, &apps); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), apps)
			}
			if len(apps) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No apps yet. Make one with `mk new <name> --image <image>`.")
				return nil
			}
			apps = withDetails(c, apps)
			rows := [][]string{}
			for _, a := range apps {
				u := ""
				if len(a.URLs) > 0 {
					u = a.URLs[0]
				}
				rows = append(rows, []string{a.Name, dash(a.Environment), dash(a.ClusterName), a.Status, dash(processes(a)), dash(u)})
			}
			table(cmd.OutOrStdout(), []string{"NAME", "ENV", "CLUSTER", "STATUS", "PROCESSES", "URL"}, rows)
			return nil
		},
	}
}

// Cluster is a cluster as the API shows it.
type Cluster struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Tailscale bool   `json:"tailscale"`
	NodeCount int    `json:"node_count"`
	Servers   int    `json:"servers"`
	Agents    int    `json:"agents"`
}

func (o *options) clusters(c *Client) ([]Cluster, error) {
	var cl []Cluster
	return cl, c.Do("GET", "/api/clusters", nil, &cl)
}

// pickCluster finds a cluster by name; with no name it takes the only one.
func pickCluster(cl []Cluster, name string) (Cluster, error) {
	if name == "" {
		switch len(cl) {
		case 0:
			return Cluster{}, errors.New("there is no cluster yet: make one with `mk cluster new <name>`")
		case 1:
			return cl[0], nil
		}
		var names []string
		for _, x := range cl {
			names = append(names, x.Name)
		}
		return Cluster{}, fmt.Errorf("which cluster? choose with --cluster (%s)", strings.Join(names, ", "))
	}
	for _, x := range cl {
		if x.Name == name {
			return x, nil
		}
	}
	return Cluster{}, fmt.Errorf("no cluster named %q", name)
}

type findingView struct {
	Service string `json:"service"`
	Field   string `json:"field"`
	Summary string `json:"summary"`
	Reason  string `json:"reason"`
	Blocker bool   `json:"blocker"`
}

func newCmd(o *options) *cobra.Command {
	var image, git, ref, dir, composeFile, specFile, clusterName, domain, svc string
	var port int
	var deployNow, noWait, doLink bool
	cmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Make an app from an image, a Git repository, a compose file or a spec",
		Example: `  mk new web --image nginx --port 80
  mk new api --git https://github.com/me/api --port 8080 --deploy
  mk new shop --compose docker-compose.yml
  mk new site --file site.yaml -e prod`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !appNameRe.MatchString(name) {
				return errors.New("the name is lowercase letters, digits and dashes, starting with a letter")
			}
			sources := 0
			for _, s := range []string{image, git, composeFile, specFile} {
				if s != "" {
					sources++
				}
			}
			if sources != 1 {
				return errors.New("say where the app comes from: one of --image, --git, --compose or --file")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			cl, err := o.clusters(c)
			if err != nil {
				return err
			}
			cluster, err := pickCluster(cl, clusterName)
			if err != nil {
				return err
			}

			var text string
			switch {
			case specFile != "":
				b, err := os.ReadFile(specFile)
				if err != nil {
					return err
				}
				text = string(b)
			case composeFile != "":
				b, err := os.ReadFile(composeFile)
				if err != nil {
					return err
				}
				var res struct {
					Spec       string        `json:"spec"`
					Findings   []findingView `json:"findings"`
					Deployable bool          `json:"deployable"`
					Problem    string        `json:"problem"`
				}
				req := map[string]any{"name": name, "files": []map[string]string{{"name": filepath.Base(composeFile), "content": string(b)}}}
				if err := c.Do("POST", "/api/compose/import", req, &res); err != nil {
					return err
				}
				for _, f := range res.Findings {
					mark := "note"
					if f.Blocker {
						mark = "BLOCKER"
					}
					where := f.Field
					if f.Service != "" {
						where = f.Service + "." + f.Field
					}
					fmt.Fprintf(cmd.ErrOrStderr(), "  %s %s: %s\n", mark, where, f.Summary)
				}
				if !res.Deployable {
					return fmt.Errorf("the compose file cannot be deployed as it is: %s", dash(res.Problem))
				}
				text = res.Spec
			default:
				text, err = simpleSpec(name, svc, image, git, ref, dir, domain, port)
				if err != nil {
					return err
				}
			}

			body := map[string]any{"cluster_id": cluster.ID, "spec": text}
			if o.env != "" {
				body["environment"] = o.env
			}
			var app App
			if err := c.Do("POST", "/api/apps", body, &app); err != nil {
				return err
			}
			if doLink {
				if err := writeLink(linkFor(app), app.Name); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "could not write .minikloud:", err)
				}
			}
			if o.json && !deployNow {
				return printJSON(cmd.OutOrStdout(), app)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Made %s on %s (draft).\n", app.Name, cluster.Name)
			if app.Problem != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "It cannot be deployed yet: %s\n", app.Problem)
				return nil
			}
			if !deployNow {
				fmt.Fprintf(cmd.OutOrStdout(), "Deploy it with `mk deploy %s`.\n", app.Name)
				return nil
			}
			return runDeploy(cmd, o, c, app, noWait, false)
		},
	}
	f := cmd.Flags()
	f.StringVar(&image, "image", "", "a container image to run")
	f.StringVar(&git, "git", "", "a Git repository with a Dockerfile; minikloud builds it on each deploy")
	f.StringVar(&ref, "ref", "", "branch, tag or commit to build (with --git)")
	f.StringVar(&dir, "dir", "", "build context inside the repository (with --git)")
	f.StringVar(&composeFile, "compose", "", "a docker-compose file to convert")
	f.StringVar(&specFile, "file", "", "a minikloud spec (YAML)")
	f.StringVar(&clusterName, "cluster", "", "cluster to run on (default: the only one)")
	f.StringVar(&svc, "service", "web", "name of the process, for --image and --git")
	f.IntVar(&port, "port", 0, "the port the app listens on; makes it a web process")
	f.StringVar(&domain, "domain", "", "a host name to serve it on (DNS must point at the cluster)")
	f.BoolVar(&deployNow, "deploy", false, "deploy right away")
	f.BoolVar(&noWait, "no-wait", false, "with --deploy, do not wait for the deploy to finish")
	f.BoolVar(&doLink, "link", false, "write .minikloud here, so later commands need no app name")
	return cmd
}

func simpleSpec(name, svc, image, git, ref, dir, domain string, port int) (string, error) {
	if !appNameRe.MatchString(svc) {
		return "", errors.New("--service: lowercase letters, digits and dashes")
	}
	s := map[string]any{}
	if image != "" {
		s["image"] = image
	} else {
		b := map[string]any{"repo": git}
		if ref != "" {
			b["ref"] = ref
		}
		if dir != "" {
			b["dir"] = dir
		}
		s["build"] = b
	}
	if port > 0 {
		s["port"] = port
	}
	if domain != "" {
		s["domains"] = []string{domain}
	}
	out, err := yaml.Marshal(map[string]any{"name": name, "services": map[string]any{svc: s}})
	return string(out), err
}

// linkFor is what to remember of an app: its base name and environment, or
// just its name when it is in no environment.
func linkFor(a App) link {
	if a.Base == "" {
		return link{App: a.Name}
	}
	return link{App: a.Base, Env: a.Environment}
}

func writeLink(l link, label string) error {
	b, err := yaml.Marshal(l)
	if err != nil {
		return err
	}
	return os.WriteFile(linkFile, b, 0o644)
}

func linkCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "link <app>",
		Short: "Remember the app in this directory, so commands need no name",
		Long:  "Writes .minikloud here. Add -e <env> to remember one of an app's environments.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var apps []App
			if err := c.Do("GET", "/api/apps", nil, &apps); err != nil {
				return err
			}
			a, err := pickApp(apps, args[0], o.env)
			if err != nil {
				return err
			}
			if err := writeLink(linkFor(a), a.Name); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Linked to %s (%s). Try `mk status`.\n", a.Name, linkFile)
			return nil
		},
	}
}

func deployCmd(o *options) *cobra.Command {
	var noWait, allowResources bool
	cmd := &cobra.Command{
		Use:   "deploy [app]",
		Short: "Deploy an app and follow the job",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			return runDeploy(cmd, o, c, a, noWait, allowResources)
		},
	}
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "start the deploy and return")
	cmd.Flags().BoolVar(&allowResources, "allow-resource-changes", false, "let the deploy change or destroy cloud resources")
	return cmd
}

func runDeploy(cmd *cobra.Command, o *options, c *Client, a App, noWait, allowResources bool) error {
	q, err := o.confirmQuery(a, "deploy it")
	if err != nil {
		return err
	}
	var job Job
	body := map[string]any{"allow_resource_changes": allowResources}
	if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/deploy%s", a.ID, q), body, &job); err != nil {
		return err
	}
	return finishJob(cmd, o, c, job, noWait, "Deploying "+a.Name)
}

// finishJob follows a job, or says how to, with --no-wait.
func finishJob(cmd *cobra.Command, o *options, c *Client, job Job, noWait bool, what string) error {
	out := cmd.OutOrStdout()
	if o.json {
		out = cmd.ErrOrStderr()
	}
	if noWait {
		if o.json {
			return printJSON(cmd.OutOrStdout(), job)
		}
		fmt.Fprintf(out, "%s: job %d started. Follow it with `mk job %d -f`.\n", what, job.ID, job.ID)
		return nil
	}
	fmt.Fprintf(out, "%s (job %d)...\n", what, job.ID)
	if err := c.Follow(out, job.ID); err != nil {
		return err
	}
	fmt.Fprintln(out, "Done.")
	return nil
}

type workload struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Desired  int    `json:"desired"`
	Ready    int    `json:"ready"`
	Schedule string `json:"schedule"`
	LastRun  string `json:"last_run"`
}

// Pod is a pod of an app.
type Pod struct {
	Name       string   `json:"name"`
	Process    string   `json:"process"`
	Phase      string   `json:"phase"`
	Reason     string   `json:"reason"`
	Ready      bool     `json:"ready"`
	Restarts   int      `json:"restarts"`
	StartedAt  string   `json:"started_at"`
	Containers []string `json:"containers"`
}

func statusCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "status [app]",
		Short: "Show an app: processes, pods and its last deploy",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			var st struct {
				Workloads []workload `json:"workloads"`
				Error     string     `json:"error"`
			}
			var pods struct {
				Pods  []Pod  `json:"pods"`
				Error string `json:"error"`
			}
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/status", a.ID), nil, &st); err != nil {
				return err
			}
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/pods", a.ID), nil, &pods); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), map[string]any{"app": a, "workloads": st.Workloads, "pods": pods.Pods})
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s", a.Name)
			if a.Environment != "" {
				fmt.Fprintf(w, "  (%s environment", a.Environment)
				if a.Protected {
					fmt.Fprint(w, ", protected")
				}
				fmt.Fprint(w, ")")
			}
			fmt.Fprintf(w, "\n  cluster   %s\n  status    %s", dash(a.ClusterName), a.Status)
			if a.DeployedAt != nil {
				fmt.Fprintf(w, "  (deployed %s)", ago(a.DeployedAt))
			}
			fmt.Fprintln(w)
			if len(a.URLs) > 0 {
				fmt.Fprintf(w, "  urls      %s\n", strings.Join(a.URLs, ", "))
			}
			if a.Problem != "" {
				fmt.Fprintf(w, "  problem   %s\n", a.Problem)
			}
			for _, m := range a.Warnings {
				fmt.Fprintf(w, "  warning   %s\n", m)
			}
			if st.Error != "" {
				fmt.Fprintf(w, "  cluster   could not be asked: %s\n", st.Error)
			}
			if len(st.Workloads) > 0 {
				fmt.Fprintln(w)
				rows := [][]string{}
				for _, k := range st.Workloads {
					ready := fmt.Sprintf("%d/%d", k.Ready, k.Desired)
					if k.Kind == "CronJob" {
						ready = k.Schedule
					}
					rows = append(rows, []string{k.Name, k.Kind, ready})
				}
				table(w, []string{"PROCESS", "KIND", "READY"}, rows)
			}
			if len(pods.Pods) > 0 {
				fmt.Fprintln(w)
				rows := [][]string{}
				for _, p := range pods.Pods {
					state := p.Phase
					if p.Reason != "" {
						state = p.Reason
					}
					rows = append(rows, []string{p.Name, p.Process, state, strconv.Itoa(p.Restarts)})
				}
				table(w, []string{"POD", "PROCESS", "STATE", "RESTARTS"}, rows)
			}
			return nil
		},
	}
}

func logsCmd(o *options) *cobra.Command {
	var follow bool
	var process string
	var tail int
	var previous bool
	var since string
	cmd := &cobra.Command{
		Use:   "logs [app]",
		Short: "Show an app's logs",
		Example: `  mk logs web
  mk logs web -f -p worker
  mk logs web --since 15m
  mk logs --tail 500`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			if since != "" && !cmd.Flags().Changed("tail") {
				tail = 2000 // everything of the period, up to what the server reads
			}
			return streamLogs(cmd.OutOrStdout(), c, a, process, tail, follow, previous, since)
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")
	cmd.Flags().StringVarP(&process, "process", "p", "", "only this process (default: all)")
	cmd.Flags().IntVar(&tail, "tail", 100, "lines to start with, per pod")
	cmd.Flags().BoolVar(&previous, "previous", false, "the log of the container before the last restart")
	cmd.Flags().StringVar(&since, "since", "", "only what is newer than this: 90s, 10m, 2h")
	return cmd
}

func streamLogs(w io.Writer, c *Client, a App, process string, tail int, follow, previous bool, since string) error {
	prev := map[string][]string{}
	for round := 0; ; round++ {
		var pods struct {
			Pods  []Pod  `json:"pods"`
			Error string `json:"error"`
		}
		if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/pods", a.ID), nil, &pods); err != nil {
			return err
		}
		if pods.Error != "" {
			return errors.New(pods.Error)
		}
		var picked []Pod
		for _, p := range pods.Pods {
			if process != "" && p.Process != process {
				continue
			}
			// Release and backup pods are jobs, not the app's own processes.
			if process == "" && (p.Process == "release" || strings.HasPrefix(p.Process, "backup")) {
				continue
			}
			picked = append(picked, p)
		}
		if len(picked) == 0 {
			if process != "" {
				return fmt.Errorf("no pod of the process %q is running", process)
			}
			return errors.New("no pods are running: deploy the app first")
		}
		sort.Slice(picked, func(i, j int) bool { return picked[i].Name < picked[j].Name })
		for _, p := range picked {
			container := ""
			if len(p.Containers) > 0 {
				container = p.Containers[0]
			}
			q := url.Values{"pod": {p.Name}, "container": {container}, "tail": {strconv.Itoa(tail)}}
			if previous {
				q.Set("previous", "true")
			}
			// Following reads a moving window after the first look; the period
			// only sets where that starts.
			if since != "" && round == 0 {
				q.Set("since", since)
			}
			var res struct {
				Log string `json:"log"`
			}
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/logs?%s", a.ID, q.Encode()), nil, &res); err != nil {
				if follow {
					continue
				}
				return err
			}
			lines := splitLines(res.Log)
			fresh := lines
			if old, ok := prev[p.Name]; ok {
				fresh = newLines(old, lines)
			}
			prev[p.Name] = lines
			prefix := ""
			if len(picked) > 1 {
				prefix = strings.TrimPrefix(p.Name, a.Name+"-") + " | "
			}
			for _, l := range fresh {
				fmt.Fprintln(w, prefix+l)
			}
		}
		if !follow || previous {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// newLines returns the lines of cur that were not in prev. The log is read as
// a window of its last lines, so the window moves: the lines both share are
// the end of prev and the start of cur.
func newLines(prev, cur []string) []string {
	max := len(prev)
	if len(cur) < max {
		max = len(cur)
	}
	for m := max; m > 0; m-- {
		same := true
		for i := 0; i < m; i++ {
			if prev[len(prev)-m+i] != cur[i] {
				same = false
				break
			}
		}
		if same {
			return cur[m:]
		}
	}
	return cur
}

func openCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "open [app]",
		Short: "Open the app in the browser",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			var full App
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d", a.ID), nil, &full); err != nil {
				return err
			}
			if len(full.URLs) == 0 {
				return fmt.Errorf("%s has no domain; add one with `mk spec edit`", a.Name)
			}
			fmt.Fprintln(cmd.OutOrStdout(), full.URLs[0])
			var open *exec.Cmd
			switch runtime.GOOS {
			case "darwin":
				open = exec.Command("open", full.URLs[0])
			case "windows":
				open = exec.Command("rundll32", "url.dll,FileProtocolHandler", full.URLs[0])
			default:
				open = exec.Command("xdg-open", full.URLs[0])
			}
			_ = open.Start() // no browser (an SSH session) is fine: the URL is printed
			return nil
		},
	}
}

var sizeNames = map[string]bool{"small": true, "medium": true, "large": true}

func scaleCmd(o *options) *cobra.Command {
	var noDeploy bool
	cmd := &cobra.Command{
		Use:   "scale [app] <process>=<replicas>[:<size>] ...",
		Short: "Change replicas and size of processes, and deploy",
		Long: `Each assignment is a process and what to change: a number of replicas, a size
(small, medium, large), or both as 3:large. What you leave out stays as it is.
In an environment the change applies to that environment only.`,
		Example: `  mk scale web=3
  mk scale web=large worker=2:medium
  mk scale myapp web=3 -e prod`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := ""
			var assigns []string
			for _, a := range args {
				if strings.Contains(a, "=") {
					assigns = append(assigns, a)
				} else if ref == "" {
					ref = a
				} else {
					return fmt.Errorf("%q: expected process=replicas", a)
				}
			}
			if len(assigns) == 0 {
				return errors.New("what to scale? for example: mk scale web=3")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, ref)
			if err != nil {
				return err
			}
			changes, err := scaleChanges(a, assigns)
			if err != nil {
				return err
			}
			q, err := o.confirmQuery(a, "scale it")
			if err != nil {
				return err
			}
			body := map[string]any{"services": changes, "deploy": !noDeploy, "base": a.GitCommit}
			var res struct {
				App App  `json:"app"`
				Job *Job `json:"job"`
			}
			if err := c.Do("PUT", fmt.Sprintf("/api/apps/%d/scale%s", a.ID, q), body, &res); err != nil {
				return err
			}
			if res.Job == nil {
				if o.json {
					return printJSON(cmd.OutOrStdout(), res.App)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Saved. Deploy it with `mk deploy %s`.\n", a.Name)
				return nil
			}
			return finishJob(cmd, o, c, *res.Job, false, "Scaling "+a.Name)
		},
	}
	cmd.Flags().BoolVar(&noDeploy, "no-deploy", false, "save the change without deploying it")
	return cmd
}

type scaleChange struct {
	Replicas int    `json:"replicas"`
	Size     string `json:"size"`
}

// scaleChanges turns web=3, web=large or web=3:large into what the API wants,
// filling in what the assignment leaves out from the app as it runs.
func scaleChanges(a App, assigns []string) (map[string]scaleChange, error) {
	cur := map[string]AppService{}
	var known []string
	for _, s := range a.Services {
		cur[s.Name] = s
		known = append(known, s.Name)
	}
	out := map[string]scaleChange{}
	for _, as := range assigns {
		name, val, _ := strings.Cut(as, "=")
		s, ok := cur[name]
		if !ok {
			return nil, fmt.Errorf("%s has no process %q (it has: %s)", a.Name, name, strings.Join(known, ", "))
		}
		ch := scaleChange{Replicas: s.Replicas, Size: s.Size}
		for _, part := range strings.Split(val, ":") {
			if sizeNames[part] {
				ch.Size = part
			} else if n, err := strconv.Atoi(part); err == nil {
				ch.Replicas = n
			} else {
				return nil, fmt.Errorf("%q: use a number of replicas, or small, medium or large", as)
			}
		}
		out[name] = ch
	}
	return out, nil
}

type release struct {
	ID        int64             `json:"id"`
	Version   int               `json:"version"`
	Status    string            `json:"status"`
	Trigger   string            `json:"trigger"`
	CreatedAt time.Time         `json:"created_at"`
	Images    map[string]string `json:"images"`
}

func releasesCmd(o *options) *cobra.Command {
	return &cobra.Command{
		Use:   "releases [app]",
		Short: "List an app's releases, newest first",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			var rels []release
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/releases", a.ID), nil, &rels); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), rels)
			}
			rows := [][]string{}
			for _, r := range rels {
				var imgs []string
				for k, v := range r.Images {
					imgs = append(imgs, k+"="+v)
				}
				sort.Strings(imgs)
				rows = append(rows, []string{"v" + strconv.Itoa(r.Version), r.Status, r.Trigger, ago(&r.CreatedAt), strings.Join(imgs, " ")})
			}
			table(cmd.OutOrStdout(), []string{"RELEASE", "STATUS", "TRIGGER", "WHEN", "IMAGES"}, rows)
			return nil
		},
	}
}

func rollbackCmd(o *options) *cobra.Command {
	var noWait bool
	cmd := &cobra.Command{
		Use:   "rollback [app] [release]",
		Short: "Go back to a release (default: the one before the latest)",
		Example: `  mk rollback web
  mk rollback web v3`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, want := "", ""
			switch len(args) {
			case 1:
				// "mk rollback v3" with a linked app, or "mk rollback web".
				if _, err := strconv.Atoi(strings.TrimPrefix(args[0], "v")); err == nil && strings.HasPrefix(args[0], "v") {
					want = args[0]
				} else {
					ref = args[0]
				}
			case 2:
				ref, want = args[0], args[1]
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, ref)
			if err != nil {
				return err
			}
			var rels []release
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/releases", a.ID), nil, &rels); err != nil {
				return err
			}
			var target *release
			if want == "" {
				if len(rels) < 2 {
					return errors.New("there is no earlier release to go back to")
				}
				target = &rels[1]
			} else {
				n, err := strconv.Atoi(strings.TrimPrefix(want, "v"))
				if err != nil {
					return fmt.Errorf("%q is not a release: use a number like v3 (see `mk releases`)", want)
				}
				for i := range rels {
					if rels[i].Version == n {
						target = &rels[i]
					}
				}
				if target == nil {
					return fmt.Errorf("%s has no release v%d", a.Name, n)
				}
			}
			q, err := o.confirmQuery(a, "roll it back")
			if err != nil {
				return err
			}
			if !o.yes && q == "" {
				if err := confirm(o, fmt.Sprintf("Roll %s back to v%d?", a.Name, target.Version)); err != nil {
					return err
				}
			}
			var job Job
			if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/releases/%d/rollback%s", a.ID, target.ID, q), nil, &job); err != nil {
				return err
			}
			return finishJob(cmd, o, c, job, noWait, fmt.Sprintf("Rolling %s back to v%d", a.Name, target.Version))
		},
	}
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "start the rollback and return")
	return cmd
}

func promoteCmd(o *options) *cobra.Command {
	var noWait bool
	cmd := &cobra.Command{
		Use:   "promote [app] <from> <to>",
		Short: "Deploy to one environment the images another one runs",
		Example: `  mk promote shop dev prod
  mk promote dev prod        # in a directory linked to shop`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := ""
			if len(args) == 3 {
				ref, args = args[0], args[1:]
			}
			from, to := args[0], args[1]
			if ref == "" {
				ref = o.app
			}
			if ref == "" {
				if l, ok := findLink(); ok {
					ref = l.App
				}
			}
			if ref == "" {
				return errors.New("which app? name it first, or run `mk link <app>`")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			var apps []App
			if err := c.Do("GET", "/api/apps", nil, &apps); err != nil {
				return err
			}
			src, err := pickApp(apps, ref, from)
			if err != nil {
				return err
			}
			dst, err := pickApp(apps, ref, to)
			if err != nil {
				return err
			}
			var plan []struct {
				Service string `json:"service"`
				Current string `json:"current"`
				Next    string `json:"next"`
			}
			if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/promote?from=%d", dst.ID, src.ID), nil, &plan); err != nil {
				return err
			}
			w := cmd.ErrOrStderr()
			changed := 0
			for _, p := range plan {
				if p.Current != p.Next {
					changed++
					fmt.Fprintf(w, "  %s: %s -> %s\n", p.Service, dash(p.Current), p.Next)
				}
			}
			if changed == 0 {
				fmt.Fprintf(w, "%s already runs what %s does.\n", dst.Name, src.Name)
				return nil
			}
			q, err := o.confirmQuery(dst, "promote into it")
			if err != nil {
				return err
			}
			if q == "" {
				if err := confirm(o, fmt.Sprintf("Promote %s to %s?", src.Name, dst.Name)); err != nil {
					return err
				}
			}
			sep := "?"
			if q != "" {
				sep = "&"
			}
			var job Job
			if err := c.Do("POST", fmt.Sprintf("/api/apps/%d/promote%s%sfrom=%d", dst.ID, q, sep, src.ID), nil, &job); err != nil {
				return err
			}
			return finishJob(cmd, o, c, job, noWait, fmt.Sprintf("Promoting %s to %s", from, to))
		},
	}
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "start the promotion and return")
	return cmd
}

func rmCmd(o *options) *cobra.Command {
	var destroyResources bool
	cmd := &cobra.Command{
		Use:     "rm <app>",
		Aliases: []string{"delete"},
		Short:   "Delete an app and take it off the cluster",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, args[0])
			if err != nil {
				return err
			}
			what := fmt.Sprintf("This removes %s from the cluster, with its data volumes.", a.Name)
			if err := typeName(o, what, a.Name); err != nil {
				return err
			}
			q := url.Values{"confirm": {a.Name}}
			if destroyResources {
				q.Set("destroy_resources", a.Name)
			}
			if err := c.Do("DELETE", fmt.Sprintf("/api/apps/%d?%s", a.ID, q.Encode()), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted %s.\n", a.Name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&destroyResources, "destroy-resources", false, "also destroy the cloud resources (buckets, databases) the app made")
	return cmd
}

func specCmd(o *options) *cobra.Command {
	var file string
	var deployNow bool
	cmd := &cobra.Command{
		Use:   "spec [app]",
		Short: "Show an app's spec; `spec edit` changes it",
		Long:  "The spec is the app's YAML: its processes, config, databases and domains. Secret values are left out.",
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
			fmt.Fprint(cmd.OutOrStdout(), a.Spec)
			return nil
		},
	}
	edit := &cobra.Command{
		Use:   "edit [app]",
		Short: "Change the spec in your editor",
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
			next, changed, err := editInEditor(a.Spec)
			if err != nil {
				return err
			}
			if !changed {
				fmt.Fprintln(cmd.OutOrStdout(), "No changes.")
				return nil
			}
			return o.saveSpec(cmd, c, a, next, deployNow)
		},
	}
	apply := &cobra.Command{
		Use:   "apply -f <file>",
		Short: "Replace the spec with a file (or - for stdin)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" {
				return errors.New("give the spec with -f <file>")
			}
			var b []byte
			var err error
			if file == "-" {
				b, err = io.ReadAll(cmd.InOrStdin())
			} else {
				b, err = os.ReadFile(file)
			}
			if err != nil {
				return err
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.fullApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			return o.saveSpec(cmd, c, a, string(b), deployNow)
		},
	}
	apply.Flags().StringVarP(&file, "file", "f", "", "the spec file")
	edit.Flags().BoolVar(&deployNow, "deploy", false, "deploy after saving")
	apply.Flags().BoolVar(&deployNow, "deploy", false, "deploy after saving")
	cmd.AddCommand(edit, apply)
	return cmd
}

// fullApp is resolveApp: the app comes with its spec.
func (o *options) fullApp(c *Client, ref string) (App, error) { return o.resolveApp(c, ref) }

func (o *options) saveSpec(cmd *cobra.Command, c *Client, a App, text string, deployNow bool) error {
	q, err := o.confirmQuery(a, "change its spec")
	if err != nil {
		return err
	}
	_ = q // the spec route has no confirm; the prompt above is the guard
	var saved App
	if err := c.Do("PUT", fmt.Sprintf("/api/apps/%d/spec", a.ID), map[string]any{"spec": text, "base": a.GitCommit}, &saved); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Saved the spec of %s.\n", a.Name)
	if saved.Problem != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "It cannot be deployed yet: %s\n", saved.Problem)
		return nil
	}
	if deployNow {
		return runDeploy(cmd, o, c, a, false, false)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deploy it with `mk deploy %s`.\n", a.Name)
	return nil
}

// editInEditor opens text in $VISUAL or $EDITOR and returns what was saved.
func editInEditor(text string) (string, bool, error) {
	f, err := os.CreateTemp("", "mk-*.yaml")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(text); err != nil {
		return "", false, err
	}
	f.Close()
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	ec := exec.Command(parts[0], append(parts[1:], f.Name())...)
	ec.Stdin, ec.Stdout, ec.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := ec.Run(); err != nil {
		return "", false, fmt.Errorf("the editor failed: %w", err)
	}
	b, err := os.ReadFile(f.Name())
	if err != nil {
		return "", false, err
	}
	return string(b), string(b) != text, nil
}

func hookCmd(o *options) *cobra.Command {
	var rotate bool
	cmd := &cobra.Command{
		Use:   "hook [app]",
		Short: "Show the URL a Git host calls to deploy on push",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			method := "GET"
			if rotate {
				if err := confirm(o, "Rotating the URL stops the old one working."); err != nil {
					return err
				}
				method = "POST"
			}
			var h struct {
				Path          string `json:"path"`
				Builds        bool   `json:"builds"`
				Secret        string `json:"secret"`
				RequireSigned bool   `json:"require_signed"`
			}
			if err := c.Do(method, fmt.Sprintf("/api/apps/%d/hook", a.ID), nil, &h); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd.OutOrStdout(), h)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "url      %s%s\n", c.Base, h.Path)
			if h.Secret != "" {
				fmt.Fprintf(w, "secret   %s   (the Git host's signing secret)\n", h.Secret)
			}
			if !h.Builds {
				fmt.Fprintln(w, "note     no process builds from Git, so a push has nothing to rebuild")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&rotate, "rotate", false, "make a new URL")
	return cmd
}

// configCmd edits the variables in an app's spec.
func configCmd(o *options) *cobra.Command {
	var secret, deployNow bool
	cmd := &cobra.Command{
		Use:   "config [app]",
		Short: "Show an app's variables; `config set` and `config unset` change them",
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
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(a.Spec), &doc); err != nil {
				return err
			}
			if o.json {
				var sp struct {
					Config  map[string]string `yaml:"config"`
					Secrets map[string]string `yaml:"secrets"`
				}
				_ = yaml.Unmarshal([]byte(a.Spec), &sp)
				names := []string{}
				for k := range sp.Secrets {
					names = append(names, k)
				}
				sort.Strings(names)
				return printJSON(cmd.OutOrStdout(), map[string]any{"config": sp.Config, "secrets": names})
			}
			rows := [][]string{}
			for _, kind := range []string{"config", "secrets"} {
				m := mapping(&doc, kind)
				if m == nil {
					continue
				}
				for i := 0; i+1 < len(m.Content); i += 2 {
					v := m.Content[i+1].Value
					if kind == "secrets" && !strings.HasPrefix(v, "secret://") {
						v = "(hidden)"
					}
					rows = append(rows, []string{m.Content[i].Value, kind, v})
				}
			}
			if len(rows) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No variables. Add one with `mk config set KEY=value`.")
				return nil
			}
			table(cmd.OutOrStdout(), []string{"NAME", "KIND", "VALUE"}, rows)
			return nil
		},
	}
	set := &cobra.Command{
		Use:   "set [app] KEY=value ...",
		Short: "Set variables (use -s for secrets)",
		Long:  "Variables go to every process of the app. With -s the value is a secret: kept sealed, and never shown again. A value like secret://prod/db-password refers to a secret in the secret manager.",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, kvs := o.splitAppArgs(args, true)
			if len(kvs) == 0 {
				return errors.New("what to set? for example: mk config set LOG_LEVEL=debug")
			}
			return o.editConfig(cmd, ref, deployNow, func(doc *yaml.Node) error {
				for _, kv := range kvs {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || k == "" {
						return fmt.Errorf("%q: use KEY=value", kv)
					}
					kind := "config"
					if secret || strings.HasPrefix(v, "secret://") {
						kind = "secrets"
					}
					// A name lives in one place only.
					removeKey(doc, "config", k)
					removeKey(doc, "secrets", k)
					setKey(doc, kind, k, v)
				}
				return nil
			})
		},
	}
	set.Flags().BoolVarP(&secret, "secret", "s", false, "the values are secrets")
	set.Flags().BoolVar(&deployNow, "deploy", false, "deploy after saving")
	unset := &cobra.Command{
		Use:   "unset [app] KEY ...",
		Short: "Remove variables",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, keys := o.splitAppArgs(args, false)
			return o.editConfig(cmd, ref, deployNow, func(doc *yaml.Node) error {
				for _, k := range keys {
					if !removeKey(doc, "config", k) && !removeKey(doc, "secrets", k) {
						return fmt.Errorf("there is no variable %q", k)
					}
				}
				return nil
			})
		},
	}
	unset.Flags().BoolVar(&deployNow, "deploy", false, "deploy after saving")
	cmd.AddCommand(set, unset)
	return cmd
}

// splitAppArgs separates an optional leading app name from the rest. For set,
// the rest are KEY=value pairs, so a first argument without "=" is the app.
// For unset the rest are bare names, so the first is the app only when there
// is no other way to know it (-a or a .minikloud file).
func (o *options) splitAppArgs(args []string, pairs bool) (string, []string) {
	if len(args) == 0 {
		return "", nil
	}
	if pairs {
		if !strings.Contains(args[0], "=") {
			return args[0], args[1:]
		}
		return "", args
	}
	_, linked := findLink()
	if len(args) > 1 && o.app == "" && !linked {
		return args[0], args[1:]
	}
	return "", args
}

func (o *options) editConfig(cmd *cobra.Command, ref string, deployNow bool, change func(*yaml.Node) error) error {
	c, err := o.client()
	if err != nil {
		return err
	}
	a, err := o.fullApp(c, ref)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(a.Spec), &doc); err != nil {
		return err
	}
	if err := change(&doc); err != nil {
		return err
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return o.saveSpec(cmd, c, a, string(out), deployNow)
}

// root returns the top mapping of a YAML document.
func root(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

// mapping returns the mapping under a top-level key, or nil.
func mapping(doc *yaml.Node, key string) *yaml.Node {
	r := root(doc)
	for i := 0; i+1 < len(r.Content); i += 2 {
		if r.Content[i].Value == key && r.Content[i+1].Kind == yaml.MappingNode {
			return r.Content[i+1]
		}
	}
	return nil
}

func setKey(doc *yaml.Node, section, key, value string) {
	m := mapping(doc, section)
	if m == nil {
		m = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		r := root(doc)
		r.Content = append(r.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: section}, m)
	}
	val := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

func removeKey(doc *yaml.Node, section, key string) bool {
	m := mapping(doc, section)
	if m == nil {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			if len(m.Content) == 0 {
				r := root(doc)
				for j := 0; j+1 < len(r.Content); j += 2 {
					if r.Content[j].Value == section {
						r.Content = append(r.Content[:j], r.Content[j+2:]...)
						break
					}
				}
			}
			return true
		}
	}
	return false
}

// podOf picks the pod a command should run in: the named one, or the first
// running pod of the process.
func podOf(c *Client, a App, pod, process string) (Pod, error) {
	var pods struct {
		Pods  []Pod  `json:"pods"`
		Error string `json:"error"`
	}
	if err := c.Do("GET", fmt.Sprintf("/api/apps/%d/pods", a.ID), nil, &pods); err != nil {
		return Pod{}, err
	}
	if pods.Error != "" {
		return Pod{}, errors.New(pods.Error)
	}
	var running []Pod
	procs := map[string]bool{}
	for _, p := range pods.Pods {
		if pod != "" {
			if p.Name == pod {
				return p, nil
			}
			continue
		}
		if p.Process == "release" || strings.HasPrefix(p.Process, "backup") || p.Phase != "Running" {
			continue
		}
		procs[p.Process] = true
		if process == "" || p.Process == process {
			running = append(running, p)
		}
	}
	if pod != "" {
		return Pod{}, fmt.Errorf("%s has no pod %q (see `mk status`)", a.Name, pod)
	}
	if process == "" && len(procs) > 1 {
		var names []string
		for n := range procs {
			names = append(names, n)
		}
		sort.Strings(names)
		return Pod{}, fmt.Errorf("which process? use -p (%s)", strings.Join(names, ", "))
	}
	if len(running) == 0 {
		if process != "" {
			return Pod{}, fmt.Errorf("no running pod of the process %q", process)
		}
		return Pod{}, errors.New("no pod is running: deploy the app first")
	}
	sort.Slice(running, func(i, j int) bool { return running[i].Name < running[j].Name })
	return running[0], nil
}

func execCmd(o *options) *cobra.Command {
	var process, pod, container string
	var noTTY bool
	cmd := &cobra.Command{
		Use:   "exec [app] [-- command...]",
		Short: "Run a command in an app's pod, or open a shell there",
		Long: `Runs a command in a running pod of the app and exits with its status. With no
command it opens a shell (bash if the image has it, otherwise sh). Put the
command after --, so its own flags are not read by mk.`,
		Example: `  mk exec web                         # a shell in a web pod
  mk exec web -- ls -la /app
  mk exec -p worker -- rake db:migrate
  echo 'select 1' | mk exec db -- psql -U app`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var command []string
			if i := cmd.ArgsLenAtDash(); i >= 0 {
				command, args = args[i:], args[:i]
			}
			if len(args) > 1 {
				return errors.New("name the app first, then -- and the command")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			a, err := o.resolveApp(c, optionalArg(args))
			if err != nil {
				return err
			}
			p, err := podOf(c, a, pod, process)
			if err != nil {
				return err
			}
			if container == "" && len(p.Containers) > 0 {
				container = p.Containers[0]
			}
			tty := !noTTY && isTTY(os.Stdin) && isTTY(os.Stdout)
			if len(command) == 0 {
				if !tty {
					return errors.New("a shell needs a terminal; give a command after --")
				}
				command = []string{"sh", "-c", "command -v bash >/dev/null 2>&1 && exec bash || exec sh"}
			}
			q := url.Values{"pod": {p.Name}, "container": {container}, "arg": command}
			if tty {
				q.Set("tty", "1")
			}
			// A terminal reads input; so does a command with something piped to it.
			stdin := tty || !isTTY(os.Stdin)
			if stdin {
				q.Set("stdin", "1")
			}
			if a.Protected {
				if err := typeName(o, fmt.Sprintf("%s is in the protected environment %s, and you are about to run a command in it.", a.Name, a.Environment), a.Name); err != nil {
					return err
				}
				q.Set("confirm", a.Name)
			}
			code, err := c.session(fmt.Sprintf("/api/apps/%d/exec", a.ID), q, tty, stdin, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			if code < 0 {
				return errors.New("the command was cut off before it ended")
			}
			if code != 0 {
				return exitError{code}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&process, "process", "p", "", "the process to run in (default: the app's only one)")
	cmd.Flags().StringVar(&pod, "pod", "", "a particular pod (see `mk status`)")
	cmd.Flags().StringVarP(&container, "container", "c", "", "a container of the pod")
	cmd.Flags().BoolVarP(&noTTY, "no-tty", "T", false, "do not give the command a terminal")
	return cmd
}

package kube

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Pod is one pod of an app with the numbers an operator looks at first.
type Pod struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	// App is the minikloud.io/app label.
	App string `json:"app,omitempty"`
	// Process is the minikloud.io/process label: a service, a database, a
	// backup or the release command.
	Process string `json:"process"`
	Phase   string `json:"phase"`
	// Reason is why a pod is not running well, such as CrashLoopBackOff,
	// OOMKilled or ImagePullBackOff. Empty when nothing is wrong.
	Reason     string   `json:"reason,omitempty"`
	Ready      bool     `json:"ready"`
	Restarts   int      `json:"restarts"`
	StartedAt  string   `json:"started_at,omitempty"`
	Node       string   `json:"node,omitempty"`
	Containers []string `json:"containers"`
	// MilliCPU and MemoryBytes come from the metrics server; they are nil
	// when it has no sample yet, so a missing number is not shown as zero.
	MilliCPU    *int64 `json:"milli_cpu,omitempty"`
	MemoryBytes *int64 `json:"memory_bytes,omitempty"`
}

const topMarker = "@@top"

// PodsScript prints the pods of a namespace as JSON, then a marker line, then
// `kubectl top pods` rows. A missing metrics server is not an error: the top
// part is then empty.
func PodsScript(namespace string) string {
	return fmt.Sprintf(`set -u
err=$(mktemp)
trap 'rm -f "$err"' EXIT
kubectl -n %[1]s get pods -o json </dev/null 2>"$err" || { tail -n 1 "$err"; exit 1; }
echo %[2]s
kubectl -n %[1]s top pods --no-headers </dev/null 2>/dev/null || true
`, namespace, topMarker)
}

// AllPodsUsageScript is AllPodsScript with what each pod uses, from the
// metrics server; without one the usage part is empty.
func AllPodsUsageScript() string {
	return AllPodsScript() + "echo " + topMarker + "\nkubectl top pods -A -l minikloud.io/app --no-headers </dev/null 2>/dev/null || true\n"
}

// AllPodsScript prints the pods of every app on the cluster as JSON, without
// metrics.
func AllPodsScript() string {
	return `set -u
err=$(mktemp)
trap 'rm -f "$err"' EXIT
kubectl get pods -A -l minikloud.io/app -o json </dev/null 2>"$err" || { tail -n 1 "$err"; exit 1; }
`
}

type podList struct {
	Items []struct {
		Metadata struct {
			Name      string            `json:"name"`
			Namespace string            `json:"namespace"`
			Labels    map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			NodeName   string `json:"nodeName"`
			Containers []struct {
				Name string `json:"name"`
			} `json:"containers"`
		} `json:"spec"`
		Status struct {
			Phase     string `json:"phase"`
			Reason    string `json:"reason"`
			StartTime string `json:"startTime"`
			// Init containers matter: a pod stuck in one is not ready.
			InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
			ContainerStatuses     []containerStatus `json:"containerStatuses"`
			Conditions            []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
		} `json:"status"`
	} `json:"items"`
}

type containerStatus struct {
	RestartCount int `json:"restartCount"`
	State        struct {
		Waiting    *struct{ Reason string } `json:"waiting"`
		Terminated *struct{ Reason string } `json:"terminated"`
	} `json:"state"`
	LastState struct {
		Terminated *struct{ Reason string } `json:"terminated"`
	} `json:"lastState"`
}

// ParsePods reads the output of PodsScript, sorted by process and name.
func ParsePods(out []byte) ([]Pod, error) {
	data, top, _ := strings.Cut(string(out), "\n"+topMarker+"\n")
	var l podList
	if err := json.Unmarshal([]byte(data), &l); err != nil {
		return nil, fmt.Errorf("read pods: %w", err)
	}
	usage := parseTop(top)
	pods := make([]Pod, 0, len(l.Items))
	for _, it := range l.Items {
		p := Pod{
			Name:      it.Metadata.Name,
			Namespace: it.Metadata.Namespace,
			App:       it.Metadata.Labels["minikloud.io/app"],
			Process:   it.Metadata.Labels["minikloud.io/process"],
			Phase:     it.Status.Phase,
			Reason:    it.Status.Reason,
			StartedAt: it.Status.StartTime,
			Node:      it.Spec.NodeName,
		}
		for _, c := range it.Spec.Containers {
			p.Containers = append(p.Containers, c.Name)
		}
		for _, c := range it.Status.Conditions {
			if c.Type == "Ready" {
				p.Ready = c.Status == "True"
			}
		}
		for _, c := range append(append([]containerStatus{}, it.Status.InitContainerStatuses...), it.Status.ContainerStatuses...) {
			p.Restarts += c.RestartCount
			switch {
			case c.State.Waiting != nil && c.State.Waiting.Reason != "" && c.State.Waiting.Reason != "PodInitializing":
				p.Reason = c.State.Waiting.Reason
			case c.State.Terminated != nil && c.State.Terminated.Reason != "" && c.State.Terminated.Reason != "Completed":
				p.Reason = c.State.Terminated.Reason
			case p.Reason == "" && c.LastState.Terminated != nil && c.LastState.Terminated.Reason == "OOMKilled":
				p.Reason = "OOMKilled"
			}
		}
		u, ok := usage[p.Namespace+"/"+p.Name]
		if !ok {
			u, ok = usage[p.Name]
		}
		if ok {
			cpu, mem := u.cpu, u.mem
			p.MilliCPU, p.MemoryBytes = &cpu, &mem
		}
		pods = append(pods, p)
	}
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Process != pods[j].Process {
			return pods[i].Process < pods[j].Process
		}
		return pods[i].Name < pods[j].Name
	})
	return pods, nil
}

type sample struct{ cpu, mem int64 }

// parseTop reads `kubectl top pods --no-headers` rows: name, "12m", "34Mi".
// A row that does not parse is skipped.
func parseTop(s string) map[string]sample {
	out := map[string]sample{}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		// Across namespaces a row starts with the namespace.
		key := f[0]
		if len(f) >= 4 {
			key, f = f[0]+"/"+f[1], f[1:]
		}
		cpu, ok1 := parseCPU(f[1])
		mem, ok2 := parseMemory(f[2])
		if ok1 && ok2 {
			out[key] = sample{cpu, mem}
		}
	}
	return out
}

func parseCPU(s string) (int64, bool) {
	if v, ok := strings.CutSuffix(s, "m"); ok {
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil
	}
	f, err := strconv.ParseFloat(s, 64)
	return int64(f * 1000), err == nil
}

func parseMemory(s string) (int64, bool) {
	units := []struct {
		suffix string
		mult   int64
	}{{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40}, {"K", 1000}, {"M", 1000000}, {"G", 1000000000}}
	for _, u := range units {
		if v, ok := strings.CutSuffix(s, u.suffix); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			return n * u.mult, err == nil
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

var (
	podName       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
	containerName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// sinceRe is how far back a log is read: a number and a unit, such as 90s, 10m or 2h.
var sinceRe = regexp.MustCompile(`^[1-9][0-9]{0,5}[smh]$`)

// MaxLogLines bounds how much of a log one request reads.
const MaxLogLines = 2000

// LogsScript prints the last lines of one container of one pod. previous
// reads the container that ran before the last restart, which is where a
// crash is explained. The names are checked, because they reach a shell.
func LogsScript(namespace, pod, container string, tail int, previous bool, since ...string) (string, error) {
	if !podName.MatchString(pod) {
		return "", fmt.Errorf("invalid pod name %q", pod)
	}
	if container != "" && !containerName.MatchString(container) {
		return "", fmt.Errorf("invalid container name %q", container)
	}
	if tail < 1 || tail > MaxLogLines {
		tail = 200
	}
	args := fmt.Sprintf("-n %s logs %s --tail=%d --timestamps", namespace, pod, tail)
	if len(since) > 0 && since[0] != "" {
		if !sinceRe.MatchString(since[0]) {
			return "", fmt.Errorf("invalid since %q: use a number and s, m or h, such as 10m", since[0])
		}
		args += " --since=" + since[0]
	}
	if container != "" {
		args += " -c " + container
	}
	if previous {
		args += " --previous"
	}
	return fmt.Sprintf("kubectl %s </dev/null 2>&1\n", args), nil
}

// Limits on a command run in a pod.
const (
	maxExecArgs   = 64
	maxExecArgLen = 4096
)

// ExecArgs returns the arguments of `kubectl` that run a command in a pod. The
// names are checked and every word of the command is quoted, because they reach
// a shell on the server node. With tty the command gets a terminal, with
// stdin it can read what is sent to it.
func ExecArgs(namespace, pod, container string, command []string, tty, stdin bool) (string, error) {
	if !podName.MatchString(pod) {
		return "", fmt.Errorf("invalid pod name %q", pod)
	}
	if container != "" && !containerName.MatchString(container) {
		return "", fmt.Errorf("invalid container name %q", container)
	}
	if len(command) == 0 {
		return "", fmt.Errorf("say what to run")
	}
	if len(command) > maxExecArgs {
		return "", fmt.Errorf("a command has at most %d words", maxExecArgs)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "-n %s exec", namespace)
	if stdin {
		b.WriteString(" -i")
	}
	if tty {
		b.WriteString(" -t")
	}
	b.WriteString(" " + pod)
	if container != "" {
		b.WriteString(" -c " + container)
	}
	b.WriteString(" --")
	for _, w := range command {
		if len(w) > maxExecArgLen || strings.ContainsRune(w, 0) {
			return "", fmt.Errorf("a word of the command is too long or has a NUL")
		}
		b.WriteString(" '" + strings.ReplaceAll(w, "'", `'\''`) + "'")
	}
	return b.String(), nil
}

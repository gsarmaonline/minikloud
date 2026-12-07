// Package kube reads the state of workloads from `kubectl get -o json`.
package kube

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Workload is one Deployment, StatefulSet, DaemonSet or CronJob.
type Workload struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	// Desired and Ready count pods. A CronJob has neither.
	Desired int `json:"desired"`
	Ready   int `json:"ready"`
	// Schedule and LastRun are set for a CronJob.
	Schedule string `json:"schedule,omitempty"`
	LastRun  string `json:"last_run,omitempty"`
}

// Healthy reports whether every desired pod is ready.
func (w Workload) Healthy() bool {
	if w.Kind == "CronJob" {
		return true
	}
	return w.Ready >= w.Desired
}

// GetScript prints the workloads of one namespace, or of all namespaces
// when namespace is empty, as JSON on stdout. stderr goes to a file, so a
// warning does not corrupt the JSON, and its last line is the error.
func GetScript(namespace string) string {
	scope := "-A"
	if namespace != "" {
		scope = "-n " + namespace
	}
	return fmt.Sprintf(`set -u
err=$(mktemp)
trap 'rm -f "$err"' EXIT
k3s kubectl get deployment,statefulset,daemonset,cronjob %s -o json </dev/null 2>"$err" || { tail -n 1 "$err"; exit 1; }
`, scope)
}

type list struct {
	Items []struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int   `json:"replicas"`
			Schedule string `json:"schedule"`
		} `json:"spec"`
		Status struct {
			ReadyReplicas          int    `json:"readyReplicas"`
			NumberReady            int    `json:"numberReady"`
			DesiredNumberScheduled int    `json:"desiredNumberScheduled"`
			LastScheduleTime       string `json:"lastScheduleTime"`
		} `json:"status"`
	} `json:"items"`
}

// Parse reads the output of GetScript, sorted by namespace, kind and name.
func Parse(data []byte) ([]Workload, error) {
	var l list
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("read workloads: %w", err)
	}
	out := make([]Workload, 0, len(l.Items))
	for _, it := range l.Items {
		w := Workload{Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, Kind: it.Kind}
		switch it.Kind {
		case "Deployment", "StatefulSet":
			w.Desired = 1 // an omitted replica count is one
			if it.Spec.Replicas != nil {
				w.Desired = *it.Spec.Replicas
			}
			w.Ready = it.Status.ReadyReplicas
		case "DaemonSet":
			w.Desired = it.Status.DesiredNumberScheduled
			w.Ready = it.Status.NumberReady
		case "CronJob":
			w.Schedule = it.Spec.Schedule
			w.LastRun = it.Status.LastScheduleTime
		default:
			continue
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	return out, nil
}

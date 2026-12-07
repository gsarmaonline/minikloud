package platform

import (
	"bytes"
	"context"

	"minikloud/internal/kube"
	"minikloud/internal/store"
)

// Health is how a platform component is running on a cluster, as the
// cluster reports it now (a Plan is what minikloud recorded).
type Health struct {
	Name      string          `json:"name"`
	Namespace string          `json:"namespace"`
	Workloads []kube.Workload `json:"workloads"`
	// Ready is true when the component has workloads and all are ready.
	Ready bool `json:"ready"`
}

// Health asks the cluster for the workloads of every component recorded as
// installed.
func (e *Engine) Health(ctx context.Context, clusterID int64) ([]Health, error) {
	installed, err := e.store.ClusterComponents(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := e.runner.RunOnServer(ctx, clusterID, kube.GetScript(""), &out); err != nil {
		return nil, err
	}
	all, err := kube.Parse(out.Bytes())
	if err != nil {
		return nil, err
	}
	return healthOf(e.bundle, installed, all), nil
}

func healthOf(b Bundle, installed []store.InstalledComponent, all []kube.Workload) []Health {
	out := []Health{}
	for _, in := range installed {
		c, ok := b.Lookup(in.Component)
		if !ok {
			continue
		}
		h := Health{Name: c.Name, Namespace: c.Namespace, Workloads: []kube.Workload{}}
		for _, w := range all {
			if w.Namespace == c.Namespace {
				h.Workloads = append(h.Workloads, w)
			}
		}
		h.Ready = len(h.Workloads) > 0
		for _, w := range h.Workloads {
			if !w.Healthy() {
				h.Ready = false
			}
		}
		out = append(out, h)
	}
	return out
}

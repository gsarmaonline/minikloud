package deploy

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/kube"
)

// RunUsage measures what each app and each data service uses, every interval,
// until ctx is cancelled. A cluster that cannot be reached is skipped: its
// charts show a gap.
func (e *Engine) RunUsage(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.sampleUsage(ctx)
		}
	}
}

func (e *Engine) sampleUsage(ctx context.Context) {
	clusters, err := e.store.ListClusters(ctx)
	if err != nil {
		return
	}
	apps, err := e.store.ListApps(ctx)
	if err != nil {
		return
	}
	byName := map[string]int64{}
	for _, a := range apps {
		byName[a.Name] = a.ID
	}
	for _, c := range clusters {
		if !c.Reachable() {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		var out bytes.Buffer
		err := e.runner.RunOnServer(cctx, c.ID, kube.AllPodsUsageScript(), &out)
		cancel()
		if err != nil {
			continue
		}
		pods, err := kube.ParsePods(out.Bytes())
		if err != nil {
			continue
		}
		now := time.Now()
		for subject, values := range podMeasures(pods, byName) {
			if err := e.store.AddMetrics(ctx, subject, now, values); err != nil {
				e.logger.Warn("record usage", "subject", subject, "err", err)
			}
		}
	}
}

// podMeasures adds up the pods of each app, and measures each data service on
// its own: "app:5" gets what its processes use, and "attachment:5/db" what
// the pod of the database uses. A pod with no reading from the metrics server
// adds nothing, so a missing number is not recorded as zero.
func podMeasures(pods []kube.Pod, appIDs map[string]int64) map[string]map[string]float64 {
	out := map[string]map[string]float64{}
	add := func(subject string, p kube.Pod) {
		v := out[subject]
		if v == nil {
			v = map[string]float64{"restarts": 0, "pods": 0, "ready": 0}
			out[subject] = v
		}
		v["restarts"] += float64(p.Restarts)
		v["pods"]++
		if p.Ready {
			v["ready"]++
		}
		if p.MilliCPU != nil {
			v["cpu"] += float64(*p.MilliCPU)
		}
		if p.MemoryBytes != nil {
			v["mem"] += float64(*p.MemoryBytes)
		}
	}
	for _, p := range pods {
		id, ok := appIDs[p.App]
		if !ok || p.Phase == "Succeeded" {
			continue
		}
		prefix := strconv.FormatInt(id, 10)
		// A data service is a StatefulSet named after itself.
		if p.Process != "" && p.Name == p.Process+"-0" {
			add("attachment:"+prefix+"/"+p.Process, p)
			continue
		}
		if strings.HasPrefix(p.Process, "backup") || strings.HasSuffix(p.Process, "-backup") {
			continue
		}
		add("app:"+prefix, p)
	}
	return out
}

package deploy

import (
	"bytes"
	"context"

	"minikloud/internal/kube"
	"minikloud/internal/store"
)

// Pods returns the pods of an app with their restarts and, when the metrics
// server has a sample, their CPU and memory use.
func (e *Engine) Pods(ctx context.Context, app store.App) ([]kube.Pod, error) {
	var out bytes.Buffer
	if err := e.runner.RunOnServer(ctx, app.ClusterID, kube.PodsScript(Namespace(app.Name)), &out); err != nil {
		return nil, err
	}
	return kube.ParsePods(out.Bytes())
}

// Logs returns the last lines of one container of a pod of the app. kubectl
// explains a container that has not started or has no previous run in its
// own output, so that text is returned as the log rather than as a failure.
func (e *Engine) Logs(ctx context.Context, app store.App, pod, container string, tail int, previous bool) (string, error) {
	script, err := kube.LogsScript(Namespace(app.Name), pod, container, tail, previous)
	if err != nil {
		return "", invalid("%v", err)
	}
	var out bytes.Buffer
	if err := e.runner.RunOnServer(ctx, app.ClusterID, script, &out); err != nil {
		if out.Len() > 0 {
			return out.String(), nil
		}
		return "", err
	}
	return out.String(), nil
}

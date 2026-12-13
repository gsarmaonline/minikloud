package deploy

import (
	"bytes"
	"context"

	"minikloud/internal/kube"
	"minikloud/internal/spec"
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
func (e *Engine) Logs(ctx context.Context, app store.App, pod, container string, tail int, previous bool, since string) (string, error) {
	script, err := kube.LogsScript(Namespace(app.Name), pod, container, tail, previous, since)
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

// ReleaseInfo is a release with the images its services ran.
type ReleaseInfo struct {
	store.Release
	Images map[string]string
}

// Releases lists the releases of an app, newest first.
func (e *Engine) Releases(ctx context.Context, appID int64) ([]ReleaseInfo, error) {
	rels, err := e.store.Releases(ctx, appID)
	if err != nil {
		return nil, err
	}
	out := make([]ReleaseInfo, 0, len(rels))
	for _, r := range rels {
		info := ReleaseInfo{Release: r, Images: map[string]string{}}
		if plain, err := e.box.Open(r.Spec); err == nil {
			if s, err := spec.Parse(plain); err == nil {
				for name, svc := range s.Services {
					info.Images[name] = svc.Image
				}
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// HasBuild reports whether any service of the app builds from Git.
func (e *Engine) HasBuild(app store.App) (bool, error) {
	s, err := e.Spec(app)
	if err != nil {
		return false, err
	}
	for _, svc := range s.Services {
		if svc.Build != nil {
			return true, nil
		}
	}
	return false, nil
}

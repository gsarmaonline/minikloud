package deploy

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"minikloud/internal/spec"
)

// Where builds go. BuildKit runs inside the cluster and pushes to the zot
// registry by its service name. The nodes cannot resolve that name, so pods
// pull through a proxy that every node listens on at localhost:5000, which
// container runtimes accept over plain HTTP.
const (
	buildNamespace = "minikloud-build"
	registryPush   = "zot.minikloud-registry.svc.cluster.local:5000"
	registryPull   = "localhost:5000"
)

// buildComponents must be installed on a cluster before an app can build.
var buildComponents = []string{"zot", "buildkit", "registry-proxy"}

// buildStep is one image to build before a deploy.
type buildStep struct {
	Service string
	Script  string
}

// buildTag names one deploy's images. It is a time, so every deploy rolls
// the pods that run a built image and an older tag stays in the registry.
func buildTag(now time.Time) string { return "b" + now.UTC().Format("20060102-150405") }

// planBuilds returns the spec with the image of every built service set to
// the one its build pushes, and the scripts that make those images. A spec
// without a build comes back unchanged and with no steps.
func planBuilds(s spec.Spec, tag string) (spec.Spec, []buildStep, error) {
	names := make([]string, 0, len(s.Services))
	for name, svc := range s.Services {
		if svc.Build != nil {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return s, nil, nil
	}
	sort.Strings(names)
	out := s
	out.Services = make(map[string]spec.Service, len(s.Services))
	for name, svc := range s.Services {
		out.Services[name] = svc
	}
	var steps []buildStep
	for _, name := range names {
		svc := out.Services[name]
		image := fmt.Sprintf("%s/%s:%s", Namespace(s.Name), name, tag)
		script, err := buildScript(name, *svc.Build, registryPush+"/"+image)
		if err != nil {
			return spec.Spec{}, nil, err
		}
		steps = append(steps, buildStep{Service: name, Script: script})
		svc.Image = registryPull + "/" + image
		svc.Build = nil
		out.Services[name] = svc
	}
	return out, steps, nil
}

// buildContext is the Git context BuildKit's Dockerfile frontend reads:
// URL#ref:subdirectory. A URL must end in .git, or BuildKit takes it for an
// archive to download.
func buildContext(b spec.Build) string {
	repo := strings.TrimRight(b.Repo, "/")
	if !strings.HasSuffix(repo, ".git") {
		repo += ".git"
	}
	if b.Ref == "" && b.Dir == "" {
		return repo
	}
	ctx := repo + "#" + b.Ref
	if b.Dir != "" {
		ctx += ":" + b.Dir
	}
	return ctx
}

// buildScript builds one image inside the BuildKit pod and pushes it. The
// token of a private repository is written to a file in that pod for the
// build and removed afterwards; it is not in a command line.
func buildScript(service string, b spec.Build, pushRef string) (string, error) {
	dockerfile := b.Dockerfile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	var sb strings.Builder
	sb.WriteString(`set -eu
bk() { k3s kubectl -n ` + buildNamespace + ` exec deploy/buildkitd -- "$@" </dev/null; }
`)
	fmt.Fprintf(&sb, "echo %s\n", shellQuote(fmt.Sprintf("==> Building %s from %s", service, buildContext(b))))
	sb.WriteString("k3s kubectl -n " + buildNamespace + " rollout status deploy/buildkitd --timeout=180s </dev/null\n")
	secret := ""
	if b.Token != "" {
		eof, err := heredocMarker()
		if err != nil {
			return "", err
		}
		// The heredoc adds a newline, which the pod strips.
		fmt.Fprintf(&sb, `trap 'bk rm -f /tmp/git-token >/dev/null 2>&1 || true' EXIT
k3s kubectl -n %s exec -i deploy/buildkitd -- sh -c 'umask 077; tr -d "\n" > /tmp/git-token' <<'%s'
%s
%s
`, buildNamespace, eof, b.Token, eof)
		secret = " --secret id=GIT_AUTH_TOKEN,src=/tmp/git-token"
	}
	fmt.Fprintf(&sb, `bk buildctl build --progress=plain --frontend dockerfile.v0 \
  --opt context=%s --opt filename=%s%s \
  --output type=image,name=%s,push=true,registry.insecure=true 2>&1
echo %s
`, shellQuote(buildContext(b)), shellQuote(dockerfile), secret, shellQuote(pushRef),
		shellQuote("==> Built "+pushRef))
	return sb.String(), nil
}

func heredocMarker() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "TOKEN_" + hex.EncodeToString(b), nil
}

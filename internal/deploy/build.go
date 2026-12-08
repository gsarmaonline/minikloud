package deploy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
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

// imageMarker starts the line a build script prints with the digest of the
// image it pushed: "@@image <service> sha256:...".
const imageMarker = "@@image"

// imageScanner passes output through and remembers the digests builds report.
type imageScanner struct {
	out    io.Writer
	images map[string]string // service -> digest
	buf    []byte
}

func (w *imageScanner) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.scan(string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	return n, err
}

// flush reads a last line that has no newline.
func (w *imageScanner) flush() error {
	if len(w.buf) > 0 {
		w.scan(string(w.buf))
		w.buf = nil
	}
	return nil
}

var digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (w *imageScanner) scan(line string) {
	f := strings.Fields(line)
	if len(f) == 3 && f[0] == imageMarker && digestRe.MatchString(f[2]) {
		w.images[f[1]] = f[2]
	}
}

// pinImages makes each built service run the exact image its build pushed, by
// digest, so a build that changed nothing leaves the pods alone and a
// release keeps meaning the same image.
func pinImages(s spec.Spec, steps []buildStep, digests map[string]string) spec.Spec {
	out := s
	out.Services = make(map[string]spec.Service, len(s.Services))
	for name, svc := range s.Services {
		out.Services[name] = svc
	}
	for _, step := range steps {
		if d, ok := digests[step.Service]; ok {
			svc := out.Services[step.Service]
			svc.Image = fmt.Sprintf("%s/%s/%s@%s", registryPull, Namespace(s.Name), step.Service, d)
			out.Services[step.Service] = svc
		}
	}
	return out
}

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
  --metadata-file /tmp/build-meta.json \
  --output type=image,name=%s,push=true,registry.insecure=true 2>&1
digest=$(bk cat /tmp/build-meta.json | tr -d ' \n' | sed -n 's/.*"containerimage.digest":"\([^"]*\)".*/\1/p')
bk rm -f /tmp/build-meta.json >/dev/null 2>&1 || true
if [ -z "$digest" ]; then echo "error: the build did not report an image digest"; exit 1; fi
echo %s
echo "%s $digest"
`, shellQuote(buildContext(b)), shellQuote(dockerfile), secret, shellQuote(pushRef),
		shellQuote("==> Built "+pushRef), imageMarker+" "+service)
	return sb.String(), nil
}

func heredocMarker() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "TOKEN_" + hex.EncodeToString(b), nil
}

// cleanupScript removes the images of an app from the registry that no kept
// release runs. keep holds the digests to keep; a deleted app passes none.
// The registry then frees the layers itself. It is safe to run when the
// cluster has no registry or when nothing needs deleting.
func cleanupScript(app string, keep []string) string {
	var digests []string
	for _, d := range keep {
		if digestRe.MatchString(d) {
			digests = append(digests, d)
		}
	}
	return fmt.Sprintf(`set -u
ip=$(k3s kubectl -n minikloud-registry get svc zot -o jsonpath='{.spec.clusterIP}' </dev/null 2>/dev/null || true)
if [ -z "$ip" ]; then echo "No registry on this cluster"; exit 0; fi
reg="http://$ip:5000"
keep=" %[2]s "
accept='application/vnd.oci.image.manifest.v1+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json'
repos=$(curl -fsS -m 30 "$reg/v2/_catalog?n=1000" | sed -n 's/.*"repositories":\[\(.*\)\].*/\1/p' | tr -d '"' | tr ',' ' ') || { echo "Could not list the registry"; exit 1; }
removed=0
for repo in $repos; do
  case "$repo" in app-%[1]s/*) ;; *) continue ;; esac
  tags=$(curl -fsS -m 30 "$reg/v2/$repo/tags/list" | sed -n 's/.*"tags":\[\(.*\)\].*/\1/p' | tr -d '"' | tr ',' ' ') || continue
  for tag in $tags; do
    d=$(curl -fsSI -m 30 -H "Accept: $accept" "$reg/v2/$repo/manifests/$tag" 2>/dev/null | tr -d '\r' | awk 'tolower($1)=="docker-content-digest:"{print $2}')
    [ -n "$d" ] || continue
    case "$keep" in *" $d "*) continue ;; esac
    if curl -fsS -m 30 -X DELETE "$reg/v2/$repo/manifests/$d" >/dev/null 2>&1; then
      echo "Removed $repo@$d"
      removed=$((removed + 1))
    fi
  done
done
echo "Removed $removed old image(s) of %[1]s from the registry"
`, app, strings.Join(digests, " "))
}

var pinnedDigest = regexp.MustCompile(`@(sha256:[0-9a-f]{64})$`)

// releaseDigests lists the image digests the kept releases of an app run.
func (e *Engine) releaseDigests(ctx context.Context, appID int64) ([]string, error) {
	rels, err := e.Releases(ctx, appID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rels {
		for _, img := range r.Images {
			if m := pinnedDigest.FindStringSubmatch(img); m != nil {
				out = append(out, m[1])
			}
		}
	}
	return out, nil
}

// cleanImages removes the images that no kept release runs. A failure is
// logged and does not fail the deploy: the images only take up space.
func (e *Engine) cleanImages(ctx context.Context, app store.App, log io.Writer) {
	keep, err := e.releaseDigests(ctx, app.ID)
	if err != nil {
		fmt.Fprintf(log, "==> Could not clean the registry: %v\n", err)
		return
	}
	fmt.Fprintf(log, "==> Cleaning old images from the registry\n")
	if err := e.runner.RunOnServer(ctx, app.ClusterID, cleanupScript(app.Name, keep), log); err != nil {
		fmt.Fprintf(log, "==> Could not clean the registry: %v\n", err)
	}
}

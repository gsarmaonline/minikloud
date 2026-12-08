package deploy

import (
	"fmt"
	"strings"
)

// The scripts run as root on the cluster's k3s server through `sh -s`, like
// the platform scripts: manifests arrive in quoted heredocs, every other
// command reads /dev/null, stderr is merged into stdout, and the last line
// printed on failure is the error the job shows.

const eof = "MINIKLOUD_MANIFEST_EOF"

const header = `set -eu
exec 2>&1
kq() { k3s kubectl "$@" </dev/null; }
`

// waitRollout waits for a workload, and on failure shows why.
const waitRollout = `
wait_rollout() {
  ns=$1 kind=$2 name=$3 timeout=$4
  echo "Waiting for $kind/$name"
  if ! kq -n "$ns" rollout status "$kind/$name" --timeout="$timeout"; then
    kq -n "$ns" get pods -o wide || true
    for pod in $(kq -n "$ns" get pods -l "minikloud.io/process=$name" -o name | head -n 3); do
      echo "--- $pod"
      kq -n "$ns" logs "$pod" --tail=30 --all-containers || true
    done
    echo "$name did not become ready"
    return 1
  fi
}
`

// waitRelease waits for the release Job to finish.
const waitRelease = `
wait_release() {
  ns=$1 waited=0
  echo "Waiting for the release command"
  while :; do
    line=$(kq -n "$ns" get job release -o jsonpath='{.status.succeeded},{.status.failed}' || true)
    ok=${line%%,*}
    failed=${line##*,}
    if [ "${ok:-0}" -ge 1 ]; then
      kq -n "$ns" logs job/release --tail=50 || true
      echo "The release command finished"
      return 0
    fi
    if [ "${failed:-0}" -ge 1 ]; then
      kq -n "$ns" logs job/release --tail=50 || true
      echo "The release command failed; its output is above"
      return 1
    fi
    if [ "$waited" -ge 600 ]; then
      kq -n "$ns" logs job/release --tail=50 || true
      echo "The release command did not finish in 10 minutes"
      return 1
    fi
    sleep 3
    waited=$((waited + 3))
  done
}
`

// waitJob waits for a Job to finish, and shows its log when it fails.
const waitJob = `
wait_job() {
  ns=$1 name=$2 limit=$3 waited=0
  while :; do
    line=$(kq -n "$ns" get job "$name" -o jsonpath='{.status.succeeded},{.status.failed}' || true)
    ok=${line%%,*}
    failed=${line##*,}
    if [ "${ok:-0}" -ge 1 ]; then return 0; fi
    if [ "${failed:-0}" -ge 1 ]; then
      kq -n "$ns" logs "job/$name" --tail=100 || true
      echo "$name failed; its output is above"
      return 1
    fi
    # A pod that cannot be scheduled, such as one that needs volumes on two
    # nodes, never starts. Do not wait the full limit for it.
    phase=$(kq -n "$ns" get pods -l "job-name=$name" -o jsonpath='{.items[0].status.phase}' || true)
    if [ "$phase" = Pending ] && [ "$waited" -ge 600 ]; then
      kq -n "$ns" describe pod -l "job-name=$name" | sed -n '/^Events/,$p' | tail -8 || true
      echo "$name could not start in 600 seconds; its pod is still Pending"
      return 1
    fi
    if [ "$waited" -ge "$limit" ]; then
      kq -n "$ns" logs "job/$name" --tail=100 || true
      echo "$name did not finish in $limit seconds"
      return 1
    fi
    sleep 3
    waited=$((waited + 3))
  done
}
`

// prune deletes the objects of a kind that carry the selector and are not in
// the list of names to keep.
const prune = `
prune() {
  ns=$1 kind=$2 sel=$3
  shift 3
  for n in $(kq -n "$ns" get "$kind" -l "$sel" -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}'); do
    case " $* " in
      *" $n "*) ;;
      *) echo "Removing $kind/$n, which is no longer in the spec"; kq -n "$ns" delete "$kind" "$n" --ignore-not-found --timeout=120s ;;
    esac
  done
}
`

// cleanEvicted deletes the pods the kubelet evicted from a namespace. They
// are finished records, and after a disk-pressure episode there can be dozens.
const cleanEvicted = `
clean_evicted() {
  ns=$1
  for n in $(kq -n "$ns" get pods -o jsonpath='{range .items[?(@.status.reason=="Evicted")]}{.metadata.name}{"\n"}{end}' 2>/dev/null); do
    echo "Removing the evicted pod $n"
    kq -n "$ns" delete pod "$n" --ignore-not-found --timeout=60s || true
  done
}
`

func apply(yaml string) string {
	return fmt.Sprintf("k3s kubectl apply -f - <<'%[1]s'\n%[2]s\n%[1]s\n", eof, strings.TrimRight(yaml, "\n"))
}

// Script applies a plan and waits until it is healthy.
func (p Plan) Script() (string, error) {
	var b strings.Builder
	b.WriteString(header)
	b.WriteString(waitRollout)
	b.WriteString(waitRelease)
	b.WriteString(prune)
	b.WriteString(cleanEvicted)
	ns := p.Namespace

	all := p.Base + p.Release
	for _, l := range p.Layers {
		for _, w := range l {
			all += w.YAML
		}
	}
	if strings.Contains(all, eof) {
		return "", invalid("the spec contains %s", eof)
	}

	b.WriteString("\necho '==> Namespace, configuration and data services'\n")
	b.WriteString(apply(p.Base))
	for _, name := range p.StatefulSets {
		fmt.Fprintf(&b, "wait_rollout %s statefulset %s 600s\n", ns, name)
	}

	if p.Release != "" {
		fmt.Fprintf(&b, "\necho '==> Release command'\nkq -n %s delete job release --ignore-not-found --timeout=120s\n", ns)
		b.WriteString(apply(p.Release))
		fmt.Fprintf(&b, "wait_release %s\n", ns)
	}

	for i, layer := range p.Layers {
		fmt.Fprintf(&b, "\necho '==> Processes, step %d of %d'\n", i+1, len(p.Layers))
		for _, w := range layer {
			b.WriteString(apply(w.YAML))
		}
		for _, w := range layer {
			if w.Deployment {
				fmt.Fprintf(&b, "wait_rollout %s deployment %s 300s\n", ns, w.Name)
			}
		}
	}

	b.WriteString("\necho '==> Removing what is no longer in the spec'\n")
	process := "minikloud.io/app,minikloud.io/role=process"
	config := "minikloud.io/app,minikloud.io/role=config"
	for _, k := range []struct{ kind, sel, key string }{
		{"deployment", process, "deployment"},
		{"cronjob", process, "cronjob"},
		{"service", process, "service"},
		{"ingress", process, "ingress"},
		{"cronjob", "minikloud.io/app,minikloud.io/role=backup", "cronjob-backup"},
		{"secret", "minikloud.io/app,minikloud.io/role=backup", "secret-backup"},
		{"configmap", config, "configmap"},
		{"secret", config, "secret"},
	} {
		fmt.Fprintf(&b, "prune %s %s '%s' %s\n", ns, k.kind, k.sel, strings.Join(p.Keep[k.key], " "))
	}
	fmt.Fprintf(&b, "clean_evicted %s\n", ns)
	b.WriteString("echo 'The app is deployed'\n")
	return b.String(), nil
}

// removeScript deletes an app's namespace, and with it every object and
// volume in it.
func removeScript(app string) string {
	return fmt.Sprintf("%s\nkq delete namespace %s --ignore-not-found --timeout=300s\necho 'The app is removed'\n",
		header, Namespace(app))
}

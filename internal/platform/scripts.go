package platform

import (
	"fmt"
	"strings"
)

// The scripts run as root on the cluster's k3s server node through
// `sh -s`, so the script itself arrives on stdin. Every command that is not
// fed a heredoc reads /dev/null instead, or it would eat the rest of the
// script. stderr is merged into stdout and the last line printed on failure
// is the error the job shows.

const eof = "MINIKLOUD_MANIFEST_EOF"

const scriptHeader = `set -eu
exec 2>&1
kq() { k3s kubectl "$@" </dev/null; }
`

// waitHelm waits for the k3s Helm controller's install job of a chart.
// When the HelmChart changed, the controller replaces the job, so only a job
// created at or after $since counts; an older job is the previous version.
const waitHelm = `
wait_helm() {
  name=$1 since=$2 waited=0
  echo "Waiting for the Helm install of $name"
  while :; do
    line=$(kq -n kube-system get job "helm-install-$name" \
      -o jsonpath='{.metadata.creationTimestamp},{.status.succeeded},{.status.failed}' 2>/dev/null || true)
    created=$(echo "$line" | cut -d, -f1)
    ok=$(echo "$line" | cut -d, -f2)
    failed=$(echo "$line" | cut -d, -f3)
    if [ -n "$created" ] && [ "$(date -d "$created" +%s)" -ge "$since" ]; then
      if [ "${ok:-0}" -ge 1 ]; then
        echo "The Helm install of $name finished"
        return 0
      fi
      if [ "${failed:-0}" -ge 3 ]; then
        kq -n kube-system logs "job/helm-install-$name" --tail=40 || true
        echo "The Helm install of $name failed 3 times; its log is above"
        return 1
      fi
    fi
    if [ "$waited" -ge 900 ]; then
      kq -n kube-system logs "job/helm-install-$name" --tail=40 || true
      echo "The Helm install of $name did not finish in 15 minutes"
      return 1
    fi
    sleep 5
    waited=$((waited + 5))
  done
}
`

// waitRollout waits until every workload in a namespace is rolled out.
const waitRollout = `
wait_rollout() {
  ns=$1
  for r in $(kq -n "$ns" get deployment,statefulset,daemonset -o name); do
    echo "Waiting for $r in $ns"
    if ! kq -n "$ns" rollout status "$r" --timeout=600s; then
      kq -n "$ns" get pods -o wide || true
      echo "$r in $ns is not healthy after 10 minutes"
      return 1
    fi
  done
}
`

// applyScript installs or updates a component and waits until it is
// healthy.
func applyScript(r Rendered) string {
	var b strings.Builder
	b.WriteString(scriptHeader)
	b.WriteString(waitHelm)
	b.WriteString(waitRollout)
	if r.Helm != nil {
		fmt.Fprintf(&b, `
since=$(date +%%s)
if ! out=$(k3s kubectl apply -f - <<'%[1]s'
%[2]s
%[1]s
); then
  echo "$out"
  echo "kubectl could not apply %[3]s"
  exit 1
fi
echo "$out"
case "$out" in
  *unchanged*) since=0 ;;
esac
wait_helm %[3]s "$since"
wait_rollout %[4]s
`, eof, strings.TrimRight(r.YAML, "\n"), r.Name, r.Namespace)
	} else {
		// Server-side apply: the CRDs of some manifests are too large for
		// the last-applied annotation of a client-side apply.
		fmt.Fprintf(&b, `
k3s kubectl apply --server-side --force-conflicts --field-manager=minikloud -f - <<'%[1]s'
%[2]s
%[1]s
wait_rollout %[3]s
`, eof, strings.TrimRight(r.YAML, "\n"), r.Namespace)
	}
	if r.WaitFor != "" {
		// The last line of the output becomes the job's error, so on failure it
		// is the reason the resource gives, not "timed out waiting".
		fmt.Fprintf(&b, `echo "Waiting for %[1]s to be ready"
if ! kq wait --for=condition=Ready %[1]s --timeout=180s; then
  echo "error: %[1]s is not ready: $(kq get %[1]s -o jsonpath='{.status.conditions[*].message}')"
  exit 1
fi
`, r.WaitFor)
	}
	fmt.Fprintf(&b, "echo \"%s is healthy\"\n", r.Title)
	return b.String()
}

// removeScript uninstalls a component and deletes its namespace.
func removeScript(r Rendered) string {
	var b strings.Builder
	b.WriteString(scriptHeader)
	if r.Helm != nil {
		// The Helm controller's finalizer runs helm uninstall; delete waits
		// for it.
		fmt.Fprintf(&b, `
kq -n kube-system delete helmchart %[1]s --ignore-not-found --timeout=600s
`, r.Name)
	} else {
		fmt.Fprintf(&b, `
k3s kubectl delete --ignore-not-found --timeout=600s -f - <<'%[1]s'
%[2]s
%[1]s
`, eof, strings.TrimRight(r.YAML, "\n"))
	}
	if !r.KeepNamespace {
		fmt.Fprintf(&b, "\nkq delete namespace %s --ignore-not-found --timeout=600s\n", r.Namespace)
	}
	fmt.Fprintf(&b, "echo \"%s is removed\"\n", r.Title)
	return b.String()
}

// diskCheckScript prints a warning when the server has little free disk.
const diskCheckScript = `set -eu
exec 2>&1
free_mb=$(df -Pm /var/lib | awk 'NR==2{print $4}')
if [ "${free_mb:-0}" -lt 20480 ]; then
  echo "Warning: only $((free_mb / 1024)) GB is free under /var/lib on the server. The platform pulls about 9 GB of images; the kubelet evicts pods when the disk fills."
fi
`

// cleanEvictedScript deletes the evicted pods of the platform namespaces.
func cleanEvictedScript(namespaces []string) string {
	var b strings.Builder
	b.WriteString(scriptHeader)
	b.WriteString(`
clean_evicted() {
  ns=$1
  for n in $(kq -n "$ns" get pods -o jsonpath='{range .items[?(@.status.reason=="Evicted")]}{.metadata.name}{"\n"}{end}' 2>/dev/null); do
    echo "Removing the evicted pod $n in $ns"
    kq -n "$ns" delete pod "$n" --ignore-not-found --timeout=60s || true
  done
}
`)
	for _, ns := range namespaces {
		fmt.Fprintf(&b, "clean_evicted %s\n", ns)
	}
	return b.String()
}

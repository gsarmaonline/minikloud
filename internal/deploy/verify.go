package deploy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// How often each backed-up database is tested, how often the scheduler looks
// for one that is due, and the size over which it leaves a database to be
// tested by hand: a restore needs room for the data and takes the time.
const (
	verifyEvery    = 7 * 24 * time.Hour
	verifyRetry    = 6 * time.Hour
	verifyMaxBytes = 1 << 30
	verifyTimeout  = 45 * time.Minute
)

// pgVerify restores a Postgres backup into a server of its own, started in the
// Job's scratch space, and reads every table. It runs as the postgres user.
// $1 is the backup.
const pgVerify = `set -eu
f=$1
D=/tmp/pgv/data
initdb -D "$D" -A trust -U postgres >/dev/null
pg_ctl -D "$D" -o "-c listen_addresses= -k /tmp/pgv -c fsync=off -c synchronous_commit=off -c full_page_writes=off" -w -t 120 -l /tmp/pgv/log start >/dev/null
trap 'pg_ctl -D "$D" -m immediate stop >/dev/null 2>&1 || true' EXIT
q() { psql -h /tmp/pgv -U postgres -d verify -At "$@"; }
createdb -h /tmp/pgv -U postgres verify
echo "Restoring into a scratch database"
pg_restore --exit-on-error --no-owner --no-privileges -h /tmp/pgv -U postgres -d verify "$f"
user="schemaname not in ('pg_catalog','information_schema')"
tables=$(q -c "select count(*) from pg_tables where $user")
q -F ' ' -c "select 'TABLE', schemaname||'.'||tablename, (xpath('/row/c/text()', query_to_xml(format('select count(*) as c from %I.%I', schemaname, tablename), false, true, '')))[1]::text from pg_tables where $user order by 2 limit 200"
rows=$(q -c "select coalesce(sum(((xpath('/row/c/text()', query_to_xml(format('select count(*) as c from %I.%I', schemaname, tablename), false, true, '')))[1]::text)::bigint), 0) from pg_tables where $user")
echo "VERIFIED tables=$tables rows=$rows"
`

// redisVerify loads a Redis backup into a temporary server and counts its keys.
const redisVerify = `set -eu
f=$1
cp "$f" /tmp/dump.rdb
redis-check-rdb /tmp/dump.rdb
redis-server --dir /tmp --dbfilename dump.rdb --appendonly no --save "" --port 6399 --bind 127.0.0.1 --daemonize yes >/dev/null
i=0
until redis-cli -p 6399 ping 2>/dev/null | grep -q PONG; do
  i=$((i+1)); [ "$i" -ge 120 ] && { echo "error: the scratch redis did not start; the backup may be too big to load"; exit 1; }
  sleep 1
done
keys=$(redis-cli -p 6399 dbsize)
redis-cli -p 6399 shutdown nosave 2>/dev/null || true
echo "VERIFIED keys=$keys"
`

// verifyScript is what the Job's container runs: choose the backup, stop if it
// is too big for an automatic test, and hand it to the engine's check.
// source is where it is: the volume at /backups or the copy fetched to /work.
func verifyScript(a spec.Attachment, attachment, file, source string, maxBytes int64) string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	if source == "offsite" {
		b.WriteString("f=/work/$(cat /work/NAME)\n")
	} else if file != "" {
		fmt.Fprintf(&b, "f=/backups/%s\n", file)
	} else {
		fmt.Fprintf(&b, "f=$(ls -1t /backups/%s-*%s 2>/dev/null | head -n 1 || true)\n", attachment, backupExt(a.Engine))
	}
	b.WriteString(`if [ -z "$f" ] || [ ! -f "$f" ]; then echo "SKIPPED there is no backup to test yet"; exit 0; fi
echo "FILE $(basename "$f")"
size=$(stat -c %s "$f")
`)
	if maxBytes > 0 {
		fmt.Fprintf(&b, `if [ "$size" -gt %d ]; then echo "SKIPPED the backup is $size bytes, too big for the automatic test; test it by hand"; exit 0; fi
`, maxBytes)
	}
	b.WriteString("echo \"The backup is $size bytes\"\n")
	switch a.Engine {
	case spec.EnginePostgres:
		b.WriteString("mkdir -p /tmp/pgv && chown postgres /tmp/pgv\ncat > /tmp/verify.sh <<'VERIFY_EOF'\n")
		b.WriteString(pgVerify)
		b.WriteString("VERIFY_EOF\nchmod 755 /tmp/verify.sh\nsu postgres -c \"sh /tmp/verify.sh $f\"\n")
	default:
		b.WriteString("cat > /tmp/verify.sh <<'VERIFY_EOF'\n")
		b.WriteString(redisVerify)
		b.WriteString("VERIFY_EOF\nsh /tmp/verify.sh \"$f\"\n")
	}
	return b.String()
}

// verifyJob is the Job that tests a backup: the engine's own image, a scratch
// directory, and either the backup volume or, for the bucket's copy, an init
// container that fetches (and decrypts) the newest one into the scratch space.
func (e *Engine) verifyJob(ns, name, attName, appName string, a spec.Attachment, script string, off *Offsite, file string) (string, error) {
	scratch := obj{"name": "work", "emptyDir": obj{"sizeLimit": "8Gi"}}
	main := obj{
		"name":         "verify",
		"image":        string(a.Engine) + ":" + a.Version,
		"command":      []string{"sh", "-c", script},
		"volumeMounts": []obj{{"name": "work", "mountPath": "/work"}},
	}
	podSpec := obj{"restartPolicy": "Never", "enableServiceLinks": false, "containers": []obj{main}, "volumes": []obj{scratch}}
	if off == nil {
		// The volume belongs to the node the data runs on; the Job joins it.
		main["volumeMounts"] = append(main["volumeMounts"].([]obj), obj{"name": "backups", "mountPath": "/backups", "readOnly": true})
		podSpec["volumes"] = append(podSpec["volumes"].([]obj), obj{"name": "backups", "persistentVolumeClaim": obj{"claimName": attName + "-backups"}})
		podSpec["affinity"] = obj{"podAffinity": obj{"requiredDuringSchedulingIgnoredDuringExecution": []obj{{
			"topologyKey":   "kubernetes.io/hostname",
			"labelSelector": obj{"matchLabels": obj{labelApp: appName, labelProcess: attName}},
		}}}}
	} else {
		path := shellQuote(off.path(appName, attName))
		// A bucket that cannot be read fails the test; one with nothing in it
		// is only skipped. The newest backup has the latest time in its name.
		choose := fmt.Sprintf(`n=%s`, file)
		if file == "" {
			choose = fmt.Sprintf(`list=$(rclone lsf --files-only %s)
n=$(printf '%%s\n' "$list" | grep '^%s-.*%s$' | sort | tail -n 1)`, path, attName, strings.ReplaceAll(backupExt(a.Engine), ".", `\.`))
		}
		fetch := fmt.Sprintf(`set -eu
%s
if [ -z "$n" ]; then echo "SKIPPED there is no backup in the bucket yet"; exit 0; fi
rclone copyto %s/"$n" /work/"$n"
echo "$n" > /work/NAME
echo "Fetched $n from the bucket"
`, choose, path)
		podSpec["initContainers"] = []obj{{
			"name":         "fetch",
			"image":        rcloneImage,
			"command":      []string{"sh", "-c", fetch},
			"envFrom":      []obj{{"secretRef": obj{"name": offsiteSecret}}},
			"volumeMounts": []obj{{"name": "work", "mountPath": "/work"}},
		}}
		// A bucket with nothing in it leaves no NAME; the check then reports it.
		main["command"] = []string{"sh", "-c", `[ -f /work/NAME ] || { echo "SKIPPED there is no backup in the bucket yet"; exit 0; }` + "\n" + script}
	}
	return encode(obj{"apiVersion": "batch/v1", "kind": "Job",
		"metadata": obj{"name": name, "namespace": ns, "labels": obj{labelManaged: "minikloud", labelRole: roleBackup}},
		"spec":     obj{"backoffLimit": 0, "activeDeadlineSeconds": int(verifyTimeout.Seconds()) - 300, "ttlSecondsAfterFinished": 3600, "template": obj{"spec": podSpec}}})
}

// VerifyBackup tests that a backup of an attachment can be restored: it loads
// the newest one (or file) into a scratch database or server that is thrown
// away, and reads the data back. The live data is not touched. With offsite
// the copy tested is the one in the bucket, which also proves that it can be
// fetched and decrypted. The result is kept and shown on the app.
func (e *Engine) VerifyBackup(ctx context.Context, appID int64, attachment, file string, offsite bool) (store.Job, error) {
	return e.startVerify(ctx, appID, attachment, file, offsite, 0)
}

func (e *Engine) startVerify(ctx context.Context, appID int64, attachment, file string, offsite bool, maxBytes int64) (store.Job, error) {
	app, err := e.store.App(ctx, appID)
	if err != nil {
		return store.Job{}, err
	}
	s, err := e.Spec(app)
	if err != nil {
		return store.Job{}, err
	}
	a, ok := s.Attachments[attachment]
	if !ok {
		return store.Job{}, invalid("the app has no attachment %q", attachment)
	}
	if _, _, on := a.BackupPolicy(); !on {
		return store.Job{}, invalid("backups are off for %q", attachment)
	}
	if file != "" && (!backupFileName.MatchString(file) || !strings.HasPrefix(file, attachment+"-") || !strings.HasSuffix(file, backupExt(a.Engine))) {
		return store.Job{}, invalid("%q is not a backup of %q", file, attachment)
	}
	cluster, err := e.store.Cluster(ctx, app.ClusterID)
	if err != nil {
		return store.Job{}, err
	}
	off, err := e.offsiteOf(cluster)
	if err != nil {
		return store.Job{}, err
	}
	if offsite && off == nil {
		return store.Job{}, invalid("the cluster has no offsite backups to test")
	}
	if !offsite {
		off = nil
	}
	source := "local"
	if offsite {
		source = "offsite"
	}

	ns := Namespace(app.Name)
	name := "verify-" + attachment
	job, err := e.verifyJob(ns, name, attachment, app.Name, a, verifyScript(a, attachment, file, source, maxBytes), off, file)
	if err != nil {
		return store.Job{}, err
	}
	var script strings.Builder
	script.WriteString(header)
	script.WriteString(waitJob)
	if off != nil {
		fmt.Fprintf(&script, `
if ! kq -n %s get secret %s >/dev/null 2>&1; then
  echo "error: the bucket's settings have not reached this app yet; deploy the app again, then test"
  exit 1
fi
`, ns, offsiteSecret)
	}
	fmt.Fprintf(&script, `
ns=%[1]s
if ! kq -n "$ns" get pvc %[2]s-backups >/dev/null 2>&1; then
  echo "error: %[2]s has no backup volume; deploy the app again"
  exit 1
fi
kq -n "$ns" delete job %[3]s --ignore-not-found --timeout=60s
%[4]s
trap 'kq -n "$ns" delete job %[3]s --ignore-not-found --timeout=60s >/dev/null 2>&1 || true' EXIT
wait_job "$ns" %[3]s %[5]d || { kq -n "$ns" logs job/%[3]s --all-containers --tail=100 || true; exit 1; }
kq -n "$ns" logs job/%[3]s --all-containers
`, ns, attachment, name, apply(job), int(verifyTimeout.Seconds())-120)

	title := fmt.Sprintf("Testing the restore of %s of %s (%s copy)", attachment, app.Name, source)
	run, err := e.store.StartAppOp(ctx, app.ID, store.JobAppVerify)
	if err != nil {
		return store.Job{}, err
	}
	go func() {
		var captured bytes.Buffer
		var runErr error
		e.runner.RunJob(run, verifyTimeout, func(ctx context.Context, log io.Writer) error {
			fmt.Fprintf(log, "==> %s\n", title)
			runErr = e.runner.RunOnServer(ctx, app.ClusterID, script.String(), io.MultiWriter(log, &lockedWriter{w: &captured}))
			return runErr
		}, func(_ context.Context, err error) {
			e.recordCheck(app, attachment, source, captured.String(), err)
		})
	}()
	return run, nil
}

// lockedWriter makes a buffer safe for the writes of a job's output.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// checkResult reads what a verification printed: the file it tested, and its
// verdict. SKIPPED means there was nothing to test, or the backup was too big
// for an automatic test.
func checkResult(out string, runErr error) (file, status, detail string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "FILE "):
			file = strings.TrimPrefix(line, "FILE ")
		case strings.HasPrefix(line, "VERIFIED "):
			detail = strings.TrimPrefix(line, "VERIFIED ")
			status = store.CheckOK
		case strings.HasPrefix(line, "SKIPPED "):
			detail = strings.TrimPrefix(line, "SKIPPED ")
			status = store.CheckSkipped
		}
	}
	if runErr != nil {
		return file, store.CheckFailed, runErr.Error()
	}
	if status == "" {
		return file, store.CheckFailed, "the test finished without saying whether the backup works"
	}
	return file, status, detail
}

// recordCheck keeps the result of a test and tells the cluster's webhook about
// a failure. A test that found no backup to test is not recorded: there is
// nothing to say yet, and the page shows the missing backup already.
func (e *Engine) recordCheck(app store.App, attachment, source, out string, runErr error) {
	file, status, detail := checkResult(out, runErr)
	if status == store.CheckSkipped && file == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := store.BackupCheck{AppID: app.ID, Attachment: attachment, File: file, Source: source, Status: status, Detail: detail, CheckedAt: time.Now()}
	if err := e.store.SetBackupCheck(ctx, c); err != nil {
		e.logger.Warn("record backup check", "app", app.Name, "err", err)
		return
	}
	if status == store.CheckFailed {
		e.notify(app.ClusterID, fmt.Sprintf("❌ app %s: the backup of %s cannot be restored (%s copy): %s", app.Name, attachment, source, detail))
	}
}

// BackupChecks returns the restore tests of an app.
func (e *Engine) BackupChecks(ctx context.Context, appID int64) ([]store.BackupCheck, error) {
	return e.store.BackupChecks(ctx, appID)
}

// RunVerifier tests the restore of every backed-up database once a week, one
// per cluster at a time, until ctx ends. The copy tested is the bucket's when
// the cluster has one. A database turns it off with backup: {no_verify: true}.
func (e *Engine) RunVerifier(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	tried := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.verifyDue(ctx, tried, time.Now())
		}
	}
}

func (e *Engine) verifyDue(ctx context.Context, tried map[string]time.Time, now time.Time) {
	apps, err := e.store.ListApps(ctx)
	if err != nil {
		e.logger.Warn("verify backups: list apps", "err", err)
		return
	}
	checks, err := e.store.BackupChecks(ctx, 0)
	if err != nil {
		return
	}
	last := map[string]time.Time{}
	for _, c := range checks {
		last[fmt.Sprintf("%d/%s", c.AppID, c.Attachment)] = c.CheckedAt
	}
	started := map[int64]bool{}
	for _, app := range apps {
		if app.DeployedAt == nil || app.Status == store.AppDeploying || started[app.ClusterID] {
			continue
		}
		s, err := e.Spec(app)
		if err != nil {
			continue
		}
		for _, name := range sortedKeys(s.Attachments) {
			a := s.Attachments[name]
			if _, _, on := a.BackupPolicy(); !on || (a.Backup != nil && a.Backup.NoVerify) {
				continue
			}
			key := fmt.Sprintf("%d/%s", app.ID, name)
			if now.Sub(last[key]) < verifyEvery || now.Sub(tried[key]) < verifyRetry {
				continue
			}
			cluster, err := e.store.Cluster(ctx, app.ClusterID)
			if err != nil {
				break
			}
			off, _ := e.offsiteOf(cluster)
			if _, err := e.startVerify(ctx, app.ID, name, "", off != nil, verifyMaxBytes); err != nil {
				continue // the cluster is busy or unreachable; the next look tries again
			}
			tried[key] = now
			started[app.ClusterID] = true
			break
		}
	}
}

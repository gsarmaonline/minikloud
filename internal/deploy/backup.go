package deploy

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// BackupSetting is the backup policy of one attachment.
type BackupSetting struct {
	Attachment string      `json:"attachment"`
	Engine     spec.Engine `json:"engine"`
	Enabled    bool        `json:"enabled"`
	Schedule   string      `json:"schedule,omitempty"`
	Keep       int         `json:"keep,omitempty"`
}

// BackupFile is one backup on an attachment's volume.
type BackupFile struct {
	Attachment string    `json:"attachment"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	TakenAt    time.Time `json:"taken_at"`
	// Local is true when the backup is on the cluster, Offsite when it is in
	// the bucket. A backup in both has both.
	Local   bool `json:"local"`
	Offsite bool `json:"offsite"`
}

// BackupSettings lists the backup policy of every attachment of a spec.
func BackupSettings(s spec.Spec) []BackupSetting {
	var out []BackupSetting
	for _, name := range sortedKeys(s.Attachments) {
		a := s.Attachments[name]
		schedule, keep, on := a.BackupPolicy()
		out = append(out, BackupSetting{Attachment: name, Engine: a.Engine, Enabled: on, Schedule: schedule, Keep: keep})
	}
	return out
}

var backupFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// backupExt is the extension of the backups an engine writes.
func backupExt(e spec.Engine) string {
	if e == spec.EnginePostgres {
		return ".dump"
	}
	return ".rdb"
}

// Backups lists the backups on the volumes of an app's attachments. It asks
// the cluster, with a short Job that mounts each volume read-only.
func (e *Engine) Backups(ctx context.Context, app store.App) ([]BackupFile, error) {
	s, err := e.Spec(app)
	if err != nil {
		return nil, err
	}
	ns := Namespace(app.Name)
	cluster, err := e.store.Cluster(ctx, app.ClusterID)
	if err != nil {
		return nil, err
	}
	off, err := e.offsiteOf(cluster)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString(header)
	b.WriteString(waitJob)
	have := false
	for _, name := range sortedKeys(s.Attachments) {
		a := s.Attachments[name]
		if _, _, on := a.BackupPolicy(); !on {
			continue
		}
		have = true
		job, err := encode(opJob(ns, "backup-ls-"+name, name, a, app.Name, `for f in /backups/*; do
  [ -f "$f" ] || continue
  case "$f" in *.partial) continue ;; esac
  echo "FILE $(basename "$f") $(stat -c '%s %Y' "$f")"
done`, false))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, `
echo "ATT %[1]s"
if kq -n %[2]s get pvc %[1]s-backups >/dev/null 2>&1; then
  kq -n %[2]s delete job backup-ls-%[1]s --ignore-not-found --timeout=60s >/dev/null
%[3]s  wait_job %[2]s backup-ls-%[1]s 120
  kq -n %[2]s logs job/backup-ls-%[1]s
  kq -n %[2]s delete job backup-ls-%[1]s --ignore-not-found --timeout=60s >/dev/null
fi
`, name, ns, applyQuiet(job))
		if off != nil {
			// What the bucket has, which may be more than the volume does.
			rjob, err := encode(rcloneJob(ns, "backup-rls-"+name, "", fmt.Sprintf(
				`rclone lsf --files-only --format "ps" --separator " " %s | while read -r n s; do echo "REMOTE $n $s"; done`,
				shellQuote(off.path(app.Name, name)))))
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, `if kq -n %[2]s get secret %[4]s >/dev/null 2>&1; then
  kq -n %[2]s delete job backup-rls-%[1]s --ignore-not-found --timeout=60s >/dev/null
%[3]s  wait_job %[2]s backup-rls-%[1]s 180
  kq -n %[2]s logs job/backup-rls-%[1]s
  kq -n %[2]s delete job backup-rls-%[1]s --ignore-not-found --timeout=60s >/dev/null
fi
`, name, ns, applyQuiet(rjob), offsiteSecret)
		}
	}
	if !have {
		return nil, nil
	}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	if err := e.runner.RunOnServer(ctx, app.ClusterID, b.String(), &out); err != nil {
		return nil, err
	}
	return parseBackups(out.String()), nil
}

// applyQuiet is apply without the "created" line, which would end up in the
// output that is parsed.
func applyQuiet(yaml string) string {
	return fmt.Sprintf("k3s kubectl apply -f - >/dev/null <<'%[1]s'\n%[2]s\n%[1]s\n", eof, strings.TrimRight(yaml, "\n"))
}

// parseBackups reads the "ATT name" and "FILE name size mtime" lines of the
// listing script, newest backup first. Other lines are ignored.
func parseBackups(out string) []BackupFile {
	var files []BackupFile
	att := ""
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		switch {
		case len(f) == 2 && f[0] == "ATT":
			att = f[1]
		case len(f) == 4 && f[0] == "FILE" && att != "":
			size, err1 := strconv.ParseInt(f[2], 10, 64)
			mtime, err2 := strconv.ParseInt(f[3], 10, 64)
			if err1 != nil || err2 != nil {
				continue
			}
			files = merge(files, BackupFile{Attachment: att, Name: f[1], Size: size, TakenAt: time.Unix(mtime, 0).UTC(), Local: true})
		case len(f) == 3 && f[0] == "REMOTE" && att != "":
			size, err := strconv.ParseInt(f[2], 10, 64)
			if err != nil || !backupFileName.MatchString(f[1]) {
				continue
			}
			files = merge(files, BackupFile{Attachment: att, Name: f[1], Size: size, TakenAt: timeOfName(f[1]), Offsite: true})
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].Attachment != files[j].Attachment {
			return files[i].Attachment < files[j].Attachment
		}
		return files[i].TakenAt.After(files[j].TakenAt)
	})
	return files
}

// opJob is a one-off Job that mounts an attachment's backup volume, with the
// credentials of the attachment in its environment.
//
// near is the app whose running data service the Job must share a node with,
// or "" for a Job that starts while the service is stopped. A backup volume
// belongs to the node it was first mounted on, so a Job that mounts it from
// another node leaves the volume on the wrong node for the schedule's pods.
func opJob(ns, name, attName string, a spec.Attachment, near, script string, writable bool) obj {
	image := string(a.Engine) + ":" + a.Version
	podSpec := obj{
		"restartPolicy":      "Never",
		"enableServiceLinks": false,
		"containers": []obj{{
			"name":    "op",
			"image":   image,
			"command": []string{"sh", "-c", script},
			"envFrom": []obj{{"secretRef": obj{"name": attName + "-credentials"}}},
			"volumeMounts": []obj{
				{"name": "backups", "mountPath": "/backups", "readOnly": !writable},
			},
		}},
		"volumes": []obj{{"name": "backups", "persistentVolumeClaim": obj{"claimName": attName + "-backups"}}},
	}
	if near != "" {
		podSpec["affinity"] = obj{"podAffinity": obj{"requiredDuringSchedulingIgnoredDuringExecution": []obj{{
			"topologyKey":   "kubernetes.io/hostname",
			"labelSelector": obj{"matchLabels": obj{labelApp: near, labelProcess: attName}},
		}}}}
	}
	return obj{"apiVersion": "batch/v1", "kind": "Job",
		"metadata": obj{"name": name, "namespace": ns,
			"labels": obj{labelManaged: "minikloud", labelRole: roleBackup}},
		"spec": obj{
			"backoffLimit":            0,
			"ttlSecondsAfterFinished": 3600,
			"template":                obj{"spec": podSpec},
		}}
}

// BackupNow starts a job that takes a backup of one attachment now, with the
// same command the schedule runs.
func (e *Engine) BackupNow(ctx context.Context, appID int64, attachment string) (store.Job, error) {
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
	ns := Namespace(app.Name)
	script := fmt.Sprintf(`%[1]s%[2]s
if ! kq -n %[3]s get cronjob %[4]s-backup >/dev/null 2>&1; then
  echo "error: %[4]s has no backup schedule on the cluster yet; deploy the app again"
  exit 1
fi
name=%[4]s-backup-now-$(date +%%s)
kq -n %[3]s create job "$name" --from=cronjob/%[4]s-backup
wait_job %[3]s "$name" 900
kq -n %[3]s logs "job/$name" --tail=5
kq -n %[3]s delete job "$name" --ignore-not-found --timeout=60s
echo "The backup is done"
`, header, waitJob, ns, attachment)
	return e.startOp(ctx, app, store.JobAppBackup, fmt.Sprintf("Backing up %s of %s", attachment, app.Name), script)
}

// Restore starts a job that replaces the data of an attachment with a
// backup. The app's processes are stopped while it runs, and started again
// whether or not it works.
func (e *Engine) Restore(ctx context.Context, appID int64, attachment, file string) (store.Job, error) {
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
	if !backupFileName.MatchString(file) || !strings.HasPrefix(file, attachment+"-") || !strings.HasSuffix(file, backupExt(a.Engine)) {
		return store.Job{}, invalid("%q is not a backup of %q", file, attachment)
	}
	ns := Namespace(app.Name)

	// What to stop and start again: the Deployments, with their replicas.
	var scaled []string
	for _, name := range sortedKeys(s.Services) {
		if svc := s.Services[name]; svc.Kind() != spec.KindCron {
			scaled = append(scaled, name+":"+strconv.Itoa(svc.Replicas))
		}
	}

	cluster, err := e.store.Cluster(ctx, app.ClusterID)
	if err != nil {
		return store.Job{}, err
	}
	off, err := e.offsiteOf(cluster)
	if err != nil {
		return store.Job{}, err
	}
	fetch := ""
	if off != nil {
		if fetch, err = e.fetchScript(ns, app.Name, off, attachment, file); err != nil {
			return store.Job{}, err
		}
	}

	var b strings.Builder
	b.WriteString(header)
	b.WriteString(waitJob)
	fmt.Fprintf(&b, `
ns=%[1]s
scaled=%[2]s
restart() {
  echo "==> Starting %[3]s again"
  kq -n "$ns" scale statefulset/%[3]s --replicas=1 || true
  kq -n "$ns" rollout status statefulset/%[3]s --timeout=300s || true
  for p in $scaled; do kq -n "$ns" scale "deployment/${p%%%%:*}" --replicas="${p##*:}" || true; done
}
if ! kq -n "$ns" get pvc %[3]s-backups >/dev/null 2>&1; then
  echo "error: %[3]s has no backup volume; deploy the app again"
  exit 1
fi
same_node() {
  a=$(kq -n "$ns" get pvc "$1" -o jsonpath='{.metadata.annotations.volume\.kubernetes\.io/selected-node}' || true)
  b=$(kq -n "$ns" get pvc "$2" -o jsonpath='{.metadata.annotations.volume\.kubernetes\.io/selected-node}' || true)
  [ -z "$a" ] || [ -z "$b" ] || [ "$a" = "$b" ]
}
%[4]s%[5]secho "==> Stopping the app's processes"
trap restart EXIT
for p in $scaled; do kq -n "$ns" scale "deployment/${p%%%%:*}" --replicas=0; done
for p in $scaled; do kq -n "$ns" wait --for=delete pod -l "minikloud.io/process=${p%%%%:*}" --timeout=180s || true; done
`, ns, shellQuote(strings.Join(scaled, " ")), attachment, sameNode(a.Engine, attachment), fetch)

	var restore string
	switch a.Engine {
	case spec.EnginePostgres:
		restore = fmt.Sprintf(`set -eu
test -f /backups/%[1]s
PGPASSWORD="$POSTGRES_PASSWORD" pg_restore --single-transaction --clean --if-exists --no-owner -h %[2]s -U "$POSTGRES_USER" -d "$POSTGRES_DB" /backups/%[1]s
echo "Restored %[1]s"
`, file, attachment)
		job := opJob(ns, "restore-"+attachment, attachment, a, app.Name, restore, false)
		text, err := encode(job)
		if err != nil {
			return store.Job{}, err
		}
		fmt.Fprintf(&b, `
echo "==> Restoring %[1]s into %[2]s"
kq -n "$ns" delete job restore-%[2]s --ignore-not-found --timeout=60s
%[3]swait_job "$ns" restore-%[2]s 1800
kq -n "$ns" logs job/restore-%[2]s --tail=20
kq -n "$ns" delete job restore-%[2]s --ignore-not-found --timeout=60s
`, file, attachment, apply(text))
	default: // redis
		// Redis is stopped, so its data volume can be written. A temporary
		// server loads the backup and writes the append-only files the real
		// one starts from.
		restore = fmt.Sprintf(`set -eu
test -f /backups/%[1]s
rm -rf /data/appendonlydir /data/appendonly.aof /data/dump.rdb
cp /backups/%[1]s /data/dump.rdb
redis-server --dir /data --dbfilename dump.rdb --appendonly no --save "" --port 6399 --bind 127.0.0.1 --daemonize yes >/dev/null
i=0
until redis-cli -p 6399 ping 2>/dev/null | grep -q PONG; do
  i=$((i+1)); [ "$i" -ge 60 ] && { echo "error: the temporary redis did not start"; exit 1; }
  sleep 1
done
echo "Loaded $(redis-cli -p 6399 dbsize) keys"
redis-cli -p 6399 config set appendonly yes >/dev/null
i=0
while [ "$(redis-cli -p 6399 info persistence | tr -d '\r' | awk -F: '/^aof_rewrite_in_progress/{print $2}')" != 0 ] || \
      [ "$(redis-cli -p 6399 info persistence | tr -d '\r' | awk -F: '/^aof_rewrite_scheduled/{print $2}')" != 0 ]; do
  i=$((i+1)); [ "$i" -ge 120 ] && { echo "error: the append-only rewrite did not finish"; exit 1; }
  sleep 1
done
redis-cli -p 6399 shutdown nosave 2>/dev/null || true
chown -R "$(stat -c %%u:%%g /data)" /data
echo "Restored %[1]s"
`, file)
		job := opJob(ns, "restore-"+attachment, attachment, a, "", restore, false)
		// This Job also needs the data volume of the (stopped) Redis.
		spec0 := job["spec"].(obj)["template"].(obj)["spec"].(obj)
		c := spec0["containers"].([]obj)[0]
		c["volumeMounts"] = append(c["volumeMounts"].([]obj), obj{"name": "data", "mountPath": "/data"})
		spec0["volumes"] = append(spec0["volumes"].([]obj), obj{"name": "data", "persistentVolumeClaim": obj{"claimName": "data-" + attachment + "-0"}})
		text, err := encode(job)
		if err != nil {
			return store.Job{}, err
		}
		fmt.Fprintf(&b, `
echo "==> Stopping %[2]s"
kq -n "$ns" scale statefulset/%[2]s --replicas=0
kq -n "$ns" wait --for=delete pod/%[2]s-0 --timeout=180s || true
echo "==> Restoring %[1]s into %[2]s"
kq -n "$ns" delete job restore-%[2]s --ignore-not-found --timeout=60s
%[3]swait_job "$ns" restore-%[2]s 1800
kq -n "$ns" logs job/restore-%[2]s --tail=20
kq -n "$ns" delete job restore-%[2]s --ignore-not-found --timeout=60s
`, file, attachment, apply(text))
	}
	b.WriteString("echo \"The restore is done\"\n")
	return e.startOp(ctx, app, store.JobAppRestore, fmt.Sprintf("Restoring %s of %s from %s", attachment, app.Name, file), b.String())
}

// startOp runs a script as a job of an app.
func (e *Engine) startOp(ctx context.Context, app store.App, kind, title, script string) (store.Job, error) {
	job, err := e.store.StartAppOp(ctx, app.ID, kind)
	if err != nil {
		return store.Job{}, err
	}
	go e.runner.RunJob(job, 2*time.Hour, func(ctx context.Context, log io.Writer) error {
		fmt.Fprintf(log, "==> %s\n", title)
		return e.runner.RunOnServer(ctx, app.ClusterID, script, log)
	}, func(_ context.Context, err error) {
		if err != nil {
			e.notify(app.ClusterID, fmt.Sprintf("❌ %s failed: %v", title, err))
		}
	})
	return job, nil
}

// shellQuote quotes a value for a shell script.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// sameNode is the script lines that stop a restore early when the job could
// never start. A Redis restore writes the data volume, and its Job mounts the
// backup volume too; volumes are tied to a node, so both must be on one.
func sameNode(e spec.Engine, attachment string) string {
	if e != spec.EngineRedis {
		return ""
	}
	return fmt.Sprintf(`if ! same_node data-%[1]s-0 %[1]s-backups; then
  echo "error: the backups of %[1]s are on a different node than its data, so they cannot be restored here."
  echo "They were made before minikloud kept them together. Take a new backup and restore from that."
  exit 1
fi
`, attachment)
}

// merge adds a backup to a list, or marks the one already there as being in
// both places.
func merge(files []BackupFile, b BackupFile) []BackupFile {
	for i := range files {
		if files[i].Attachment == b.Attachment && files[i].Name == b.Name {
			files[i].Local = files[i].Local || b.Local
			files[i].Offsite = files[i].Offsite || b.Offsite
			if b.Local {
				files[i].TakenAt = b.TakenAt
			}
			return files
		}
	}
	return append(files, b)
}

var nameTime = regexp.MustCompile(`-(\d{8}T\d{6}Z)\.[a-z]+$`)

// timeOfName reads the time a backup was taken from its name, which has it
// in UTC. The bucket's own times are when the copy was made.
func timeOfName(name string) time.Time {
	m := nameTime.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}
	}
	t, err := time.Parse("20060102T150405Z", m[1])
	if err != nil {
		return time.Time{}
	}
	return t
}

// rcloneJob is a one-off Job with the offsite settings in its environment.
// With an attachment it also mounts that attachment's backup volume, to write.
func rcloneJob(ns, name, attachment, script string) obj {
	c := obj{
		"name":    "op",
		"image":   rcloneImage,
		"command": []string{"sh", "-c", script},
		"envFrom": []obj{{"secretRef": obj{"name": offsiteSecret}}},
	}
	podSpec := obj{"restartPolicy": "Never", "enableServiceLinks": false, "containers": []obj{c}}
	if attachment != "" {
		c["volumeMounts"] = []obj{{"name": "backups", "mountPath": "/backups"}}
		podSpec["volumes"] = []obj{{"name": "backups", "persistentVolumeClaim": obj{"claimName": attachment + "-backups"}}}
	}
	return obj{"apiVersion": "batch/v1", "kind": "Job",
		"metadata": obj{"name": name, "namespace": ns, "labels": obj{labelManaged: "minikloud", labelRole: roleBackup}},
		"spec":     obj{"backoffLimit": 0, "ttlSecondsAfterFinished": 3600, "template": obj{"spec": podSpec}}}
}

// fetchScript brings a backup that is only in the bucket onto the volume
// before a restore.
func (e *Engine) fetchScript(ns string, app string, off *Offsite, attachment, file string) (string, error) {
	job, err := encode(rcloneJob(ns, "restore-fetch-"+attachment, attachment, fmt.Sprintf(
		`set -eu
if [ -f /backups/%[1]s ]; then echo "%[1]s is already on the volume"; exit 0; fi
rclone copyto %[2]s /backups/%[1]s.partial
mv /backups/%[1]s.partial /backups/%[1]s
echo "Fetched %[1]s from the bucket"
`, file, shellQuote(off.path(app, attachment)+"/"+file))))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`if kq -n "$ns" get secret %[4]s >/dev/null 2>&1; then
  echo "==> Getting %[1]s from the bucket if it is not on the volume"
  kq -n "$ns" delete job restore-fetch-%[2]s --ignore-not-found --timeout=60s
%[3]s  wait_job "$ns" restore-fetch-%[2]s 1800
  kq -n "$ns" logs job/restore-fetch-%[2]s --tail=5
  kq -n "$ns" delete job restore-fetch-%[2]s --ignore-not-found --timeout=60s
fi
`, file, attachment, apply(job), offsiteSecret), nil
}

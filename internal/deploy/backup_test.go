package deploy

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

func TestRenderBackups(t *testing.T) {
	plan, err := Render(mustSpec(t, sample))
	if err != nil {
		t.Fatal(err)
	}
	base := docs(t, plan.Base)
	for _, name := range []string{"db", "cache"} {
		if find(base, "PersistentVolumeClaim", name+"-backups") == nil || find(base, "CronJob", name+"-backup") == nil {
			t.Errorf("%s has no backup volume or CronJob", name)
		}
	}
	cron := find(base, "CronJob", "db-backup")
	cspec := cron["spec"].(map[string]any)
	if cspec["schedule"] != spec.DefaultBackupSchedule || cspec["concurrencyPolicy"] != "Forbid" || cspec["timeZone"] != "Etc/UTC" {
		t.Fatalf("db schedule: %v", cspec)
	}
	pod := cspec["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	c := pod["containers"].([]any)[0].(map[string]any)
	script := c["command"].([]any)[2].(string)
	if c["image"] != "postgres:16" || !strings.Contains(script, "pg_dump -Fc -h db") || !strings.Contains(script, "tail -n +8") {
		t.Fatalf("db backup: %v\n%s", c["image"], script)
	}
	if pod["enableServiceLinks"] != false || pod["restartPolicy"] != "Never" {
		t.Fatalf("pod: %v", pod)
	}
	// The backup runs on the database's node, so its volume is created there.
	term := pod["affinity"].(map[string]any)["podAffinity"].(map[string]any)["requiredDuringSchedulingIgnoredDuringExecution"].([]any)[0].(map[string]any)
	match := term["labelSelector"].(map[string]any)["matchLabels"].(map[string]any)
	if term["topologyKey"] != "kubernetes.io/hostname" || match["minikloud.io/process"] != "db" || match["minikloud.io/app"] != "shop" {
		t.Fatalf("affinity: %v", term)
	}
	rc := find(base, "CronJob", "cache-backup")["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	if rc["image"] != "redis:7" || !strings.Contains(rc["command"].([]any)[2].(string), "redis-cli -h cache --rdb") {
		t.Fatalf("cache backup: %v", rc)
	}
	if strings.Join(plan.Keep["cronjob-backup"], ",") != "cache-backup,db-backup" {
		t.Fatalf("keep: %v", plan.Keep)
	}

	// A custom policy, and turning backups off.
	custom := strings.Replace(sample, "    version: \"16\"\n", "    version: \"16\"\n    backup:\n      schedule: \"15 5 * * 0\"\n      keep: 3\n", 1)
	custom = strings.Replace(custom, "    version: \"7\"\n", "    version: \"7\"\n    backup:\n      off: true\n", 1)
	plan, err = Render(mustSpec(t, custom))
	if err != nil {
		t.Fatal(err)
	}
	base = docs(t, plan.Base)
	cspec = find(base, "CronJob", "db-backup")["spec"].(map[string]any)
	got := cspec["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["command"].([]any)[2].(string)
	if cspec["schedule"] != "15 5 * * 0" || !strings.Contains(got, "tail -n +4") {
		t.Fatalf("custom policy: %v", cspec["schedule"])
	}
	if find(base, "CronJob", "cache-backup") != nil || find(base, "PersistentVolumeClaim", "cache-backups") != nil {
		t.Fatal("cache is backed up with backups off")
	}
	if strings.Join(plan.Keep["cronjob-backup"], ",") != "db-backup" {
		t.Fatalf("keep with backups off: %v", plan.Keep)
	}
}

func TestParseBackups(t *testing.T) {
	got := parseBackups(`==> noise
ATT cache
FILE cache-20261207T020000Z.rdb 120 1796600000
ATT db
FILE db-20261206T020000Z.dump 4096 1796500000
FILE db-20261207T020000Z.dump 8192 1796600400
FILE broken line
FILE db-bad.dump x y
`)
	if len(got) != 3 {
		t.Fatalf("parsed %d: %+v", len(got), got)
	}
	if got[0].Attachment != "cache" || got[1].Name != "db-20261207T020000Z.dump" || got[2].Size != 4096 {
		t.Fatalf("order or fields: %+v", got)
	}
	if !got[1].TakenAt.Equal(time.Unix(1796600400, 0)) {
		t.Fatalf("time: %v", got[1].TakenAt)
	}
}

func TestBackupOperations(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 4), out: "ATT db\nFILE db-20261207T020000Z.dump 100 1796600000\nATT cache\n"}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPlatformBundle(ctx, clusterID, "x"); err != nil {
		t.Fatal(err)
	}

	// Nothing to back up or restore before the first deploy.
	if _, err := e.BackupNow(ctx, app.ID, "db"); err == nil || !strings.Contains(err.Error(), "not been deployed") {
		t.Fatalf("backup before deploy: %v", err)
	}
	st.SetAppStatus(ctx, app.ID, store.AppDeployed)
	app, _ = st.App(ctx, app.ID)

	files, err := e.Backups(ctx, app)
	if err != nil || len(files) != 1 || files[0].Attachment != "db" || files[0].Size != 100 {
		t.Fatalf("backups: %+v %v", files, err)
	}

	sh, shErr := exec.LookPath("sh")
	syntax := func(name, script string) {
		t.Helper()
		if shErr != nil {
			return
		}
		cmd := exec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	syntax("list", runner.scripts[len(runner.scripts)-1])

	runner.scripts = nil
	if _, err := e.BackupNow(ctx, app.ID, "db"); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	syntax("backup now", runner.scripts[0])
	if !strings.Contains(runner.scripts[0], "create job") || !strings.Contains(runner.scripts[0], "--from=cronjob/db-backup") {
		t.Fatalf("backup script:\n%s", runner.scripts[0])
	}

	runner.scripts = nil
	if _, err := e.Restore(ctx, app.ID, "db", "db-20261207T020000Z.dump"); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	pg := runner.scripts[0]
	syntax("restore postgres", pg)
	for _, want := range []string{"scaled='web:2 worker:1'", "pg_restore --single-transaction --clean --if-exists", "trap restart EXIT", "/backups/db-20261207T020000Z.dump"} {
		if !strings.Contains(pg, want) {
			t.Errorf("postgres restore lacks %q", want)
		}
	}
	// The processes are stopped before the data is touched.
	if strings.Index(pg, "--replicas=0") > strings.Index(pg, "kind: Job") {
		t.Error("restore starts before the processes are stopped")
	}

	runner.scripts = nil
	if _, err := e.Restore(ctx, app.ID, "cache", "cache-20261207T020000Z.rdb"); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	rd := runner.scripts[0]
	syntax("restore redis", rd)
	if !strings.Contains(rd, "same_node data-cache-0 cache-backups") || strings.Index(rd, "same_node data-cache-0") > strings.Index(rd, "--replicas=0") {
		t.Error("redis restore does not check the volumes before stopping anything")
	}
	if strings.Contains(pg, "same_node data-") {
		t.Error("postgres restore checks volumes it does not mount")
	}
	for _, want := range []string{"scale statefulset/cache --replicas=0", "claimName: data-cache-0", "redis-server --dir /data", "config set appendonly yes"} {
		if !strings.Contains(rd, want) {
			t.Errorf("redis restore lacks %q", want)
		}
	}
}

func TestRestoreRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, _ := e.Create(ctx, clusterID, s)
	st.SetPlatformBundle(ctx, clusterID, "x")
	st.SetAppStatus(ctx, app.ID, store.AppDeployed)

	for _, tc := range []struct{ att, file string }{
		{"db", "../etc/passwd"},
		{"db", "db-1.dump; rm -rf /"},
		{"db", "/backups/db-1.dump"},
		{"db", "cache-1.dump"},
		{"db", "db-1.rdb"},
		{"cache", "cache-1.dump"},
		{"nope", "nope-1.dump"},
		{"db", ""},
	} {
		if _, err := e.Restore(ctx, app.ID, tc.att, tc.file); !errors.Is(err, ErrInvalid) {
			t.Errorf("Restore(%q, %q) = %v, want ErrInvalid", tc.att, tc.file, err)
		}
	}
	if len(runner.scripts) != 0 {
		t.Fatalf("a bad restore ran %d scripts", len(runner.scripts))
	}
	// Backups off: no backup and no restore.
	off := strings.Replace(sample, "    version: \"16\"\n", "    version: \"16\"\n    backup:\n      off: true\n", 1)
	s2, _ := spec.Parse([]byte(strings.Replace(off, "name: shop", "name: quiet", 1)))
	app2, _ := e.Create(ctx, clusterID, s2)
	st.SetAppStatus(ctx, app2.ID, store.AppDeployed)
	if _, err := e.BackupNow(ctx, app2.ID, "db"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("backup with backups off: %v", err)
	}
	long := strings.Replace(sample, "  db:\n", "  "+strings.Repeat("d", 41)+":\n", 1)
	ls, _ := spec.Parse([]byte(long))
	if _, err := Prepare(ls); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a long attachment name: %v", err)
	}
}

// A backup volume belongs to the node it is first mounted on. A Job that
// mounts it from another node than the database strands it there, and the
// scheduled backups then never start.
func TestOpJobRunsNextToTheDatabase(t *testing.T) {
	a := spec.Attachment{Engine: spec.EnginePostgres, Version: "16"}
	affinity := func(job obj) any {
		tpl := job["spec"].(obj)["template"].(obj)["spec"].(obj)
		return tpl["affinity"]
	}
	near := affinity(opJob("ns", "backup-ls-db", "db", a, "shop", "true", false))
	if near == nil {
		t.Fatal("a job that runs while the database is up has no pod affinity")
	}
	terms := near.(obj)["podAffinity"].(obj)["requiredDuringSchedulingIgnoredDuringExecution"].([]obj)
	match := terms[0]["labelSelector"].(obj)["matchLabels"].(obj)
	if match[labelApp] != "shop" || match[labelProcess] != "db" || terms[0]["topologyKey"] != "kubernetes.io/hostname" {
		t.Errorf("affinity = %v", terms[0])
	}
	if affinity(opJob("ns", "restore-cache", "cache", a, "", "true", false)) != nil {
		t.Error("a job that runs while the service is stopped must not wait for its pod")
	}
}

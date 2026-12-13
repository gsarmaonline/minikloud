package deploy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"minikloud/internal/kube"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

func shSyntax(t *testing.T, name, script string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		return
	}
	cmd := exec.Command(sh, "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%s: %v\n%s", name, err, out)
	}
}

func TestVerifyScripts(t *testing.T) {
	pg := spec.Attachment{Engine: spec.EnginePostgres, Version: "16"}
	rd := spec.Attachment{Engine: spec.EngineRedis, Version: "7"}
	shSyntax(t, "pgVerify", pgVerify)
	shSyntax(t, "redisVerify", redisVerify)
	for _, source := range []string{"local", "offsite"} {
		for name, a := range map[string]spec.Attachment{"db": pg, "cache": rd} {
			for _, file := range []string{"", name + "-20261207T020000Z" + backupExt(a.Engine)} {
				script := verifyScript(a, name, file, source, verifyMaxBytes)
				shSyntax(t, name+" "+source, script)
				if !strings.Contains(script, "VERIFY_EOF") || !strings.Contains(script, "SKIPPED there is no backup") || !strings.Contains(script, "echo \"FILE ") {
					t.Errorf("%s %s:\n%s", name, source, script)
				}
				if source == "local" && file == "" && !strings.Contains(script, "ls -1t /backups/"+name+"-*"+backupExt(a.Engine)) {
					t.Errorf("the newest local backup is not chosen:\n%s", script)
				}
				if source == "offsite" && !strings.Contains(script, "/work/$(cat /work/NAME)") {
					t.Errorf("the fetched copy is not used:\n%s", script)
				}
			}
		}
	}
	// A size limit is only there when asked for, so a test by hand has none.
	if s := verifyScript(pg, "db", "", "local", 0); strings.Contains(s, "too big") {
		t.Error("a test by hand is limited in size")
	}
	if s := verifyScript(pg, "db", "", "local", 5); !strings.Contains(s, "-gt 5") {
		t.Error("the size limit is missing")
	}
}

func TestVerifyJobShapes(t *testing.T) {
	e := &Engine{}
	pg := spec.Attachment{Engine: spec.EnginePostgres, Version: "16"}
	local, err := e.verifyJob("app-shop", "verify-db", "db", "shop", pg, "echo hi", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	pod := docs(t, local)[0]["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if pod["initContainers"] != nil || pod["affinity"] == nil {
		t.Fatalf("local pod: %v", pod)
	}
	main := pod["containers"].([]any)[0].(map[string]any)
	if main["image"] != "postgres:16" {
		t.Fatalf("image: %v", main["image"])
	}
	var ro bool
	for _, m := range main["volumeMounts"].([]any) {
		if mm := m.(map[string]any); mm["name"] == "backups" {
			ro = mm["readOnly"] == true
		}
	}
	if !ro {
		t.Fatal("the backup volume must be mounted read only: a test never changes a backup")
	}
	if strings.Contains(local, "offsite") {
		t.Fatalf("local job mentions the bucket:\n%s", local)
	}

	off := validOffsite()
	remote, err := e.verifyJob("app-shop", "verify-db", "db", "shop", pg, "echo hi", &off, "")
	if err != nil {
		t.Fatal(err)
	}
	pod = docs(t, remote)[0]["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	init := pod["initContainers"].([]any)[0].(map[string]any)
	script := init["command"].([]any)[2].(string)
	shSyntax(t, "fetch", script)
	if init["image"] != rcloneImage || !strings.Contains(script, "rclone lsf --files-only 'offsite:my-backups/minikloud/prod/shop/db'") ||
		!strings.Contains(script, "rclone copyto") || pod["affinity"] != nil {
		t.Fatalf("offsite pod: %v\n%s", init, script)
	}
	if strings.Contains(remote, "persistentVolumeClaim") {
		t.Fatalf("the bucket's copy needs no volume of the app:\n%s", remote)
	}
	// A named backup is fetched as it is; no listing.
	named, _ := e.verifyJob("app-shop", "verify-db", "db", "shop", pg, "echo hi", &off, "db-20261207T020000Z.dump")
	if strings.Contains(named, "rclone lsf") || !strings.Contains(named, "n=db-20261207T020000Z.dump") {
		t.Fatalf("named:\n%s", named)
	}
}

func TestCheckResult(t *testing.T) {
	file, status, detail := checkResult("FILE db-1.dump\nThe backup is 10 bytes\nTABLE public.t 3\nVERIFIED tables=1 rows=3\n", nil)
	if file != "db-1.dump" || status != store.CheckOK || detail != "tables=1 rows=3" {
		t.Fatalf("ok: %q %q %q", file, status, detail)
	}
	_, status, detail = checkResult("FILE x\nSKIPPED the backup is 9 bytes, too big\n", nil)
	if status != store.CheckSkipped || !strings.Contains(detail, "too big") {
		t.Fatalf("skipped: %q %q", status, detail)
	}
	// A failure wins over anything printed before it.
	_, status, detail = checkResult("FILE x\nVERIFIED tables=1 rows=1\n", context.DeadlineExceeded)
	if status != store.CheckFailed || !strings.Contains(detail, "deadline") {
		t.Fatalf("failed: %q %q", status, detail)
	}
	if _, status, _ = checkResult("nothing useful\n", nil); status != store.CheckFailed {
		t.Fatalf("no verdict is not a pass: %q", status)
	}
}

func TestBackupProblem(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	cron := func(schedule string, created, success time.Duration, suspended bool) kube.CronJob {
		c := kube.CronJob{Name: "db-backup", Namespace: "app-shop", App: "shop", Schedule: schedule, Suspended: suspended, Created: now.Add(-created)}
		if success > 0 {
			c.LastSuccess = now.Add(-success)
		}
		return c
	}
	h := time.Hour
	for name, tc := range map[string]struct {
		c    kube.CronJob
		want string // part of the text, or "" for no problem
	}{
		"healthy daily":       {cron("0 2 * * *", 30*24*h, 10*h, false), ""},
		"daily, a night late": {cron("0 2 * * *", 30*24*h, 40*h, false), ""},
		"daily, three days":   {cron("0 2 * * *", 30*24*h, 72*h, false), "has not succeeded since 3 days ago"},
		"suspended":           {cron("0 2 * * *", 30*24*h, 10*h, true), "suspended"},
		"new, not yet due":    {cron("0 2 * * *", 5*h, 0, false), ""},
		"never, long enough":  {cron("0 2 * * *", 5*24*h, 0, false), "has never succeeded"},
		"weekly, 6 days":      {cron("0 3 * * 0", 90*24*h, 6*24*h, false), ""},
		"weekly, 20 days":     {cron("0 3 * * 0", 90*24*h, 20*24*h, false), "20 days"},
		"unparseable":         {cron("not cron", 90*24*h, 20*24*h, false), ""},
	} {
		key, text := backupProblem(tc.c, now)
		if (tc.want == "") != (key == "") || (tc.want != "" && !strings.Contains(text, tc.want)) {
			t.Errorf("%s: key %q text %q, want %q", name, key, text, tc.want)
		}
		if key != "" && !strings.Contains(text, "shop") {
			t.Errorf("%s: the text does not name the app: %q", name, text)
		}
	}
}

func TestStaleBackups(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	settings := []BackupSetting{
		{Attachment: "db", Enabled: true, Schedule: "0 2 * * *"},
		{Attachment: "cache", Enabled: true, Schedule: "0 2 * * *"},
		{Attachment: "off", Enabled: false},
	}
	files := []BackupFile{
		{Attachment: "db", TakenAt: now.Add(-10 * time.Hour)},
		{Attachment: "db", TakenAt: now.Add(-100 * time.Hour)},
		{Attachment: "cache", TakenAt: now.Add(-80 * time.Hour)},
	}
	got := StaleBackups(settings, files, now.Add(-30*24*time.Hour), now)
	if len(got) != 1 || !strings.Contains(got[0], "cache") || !strings.Contains(got[0], "3 days") {
		t.Fatalf("stale: %v", got)
	}
	// A database with no backup is only a problem once a night has passed.
	if got := StaleBackups(settings[:1], nil, now.Add(-5*time.Hour), now); len(got) != 0 {
		t.Fatalf("a new database: %v", got)
	}
	if got := StaleBackups(settings[:1], nil, now.Add(-5*24*time.Hour), now); len(got) != 1 || !strings.Contains(got[0], "no backup") {
		t.Fatalf("an old one with no backup: %v", got)
	}
}

func TestBackupWarnings(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 4)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	w, err := e.BackupWarnings(ctx, app)
	if err != nil || len(w) != 2 || !strings.Contains(w[0], "cache") || !strings.Contains(w[0], "offsite") || !strings.Contains(w[1], "db") {
		t.Fatalf("without offsite: %v %v", w, err)
	}
	if _, err := e.SetOffsite(ctx, clusterID, validOffsite()); err != nil {
		t.Fatal(err)
	}
	if w, _ := e.BackupWarnings(ctx, app); len(w) != 0 {
		t.Fatalf("with offsite: %v", w)
	}
	// Turning a database's backups off is worse than keeping them on site.
	off := strings.Replace(sample, "    version: \"7\"\n", "    version: \"7\"\n    backup:\n      off: true\n", 1)
	s2, _ := spec.Parse([]byte(off))
	if err := e.Update(ctx, app, s2); err != nil {
		t.Fatal(err)
	}
	app, _ = st.App(ctx, app.ID)
	if w, _ := e.BackupWarnings(ctx, app); len(w) != 1 || !strings.Contains(w[0], "cache") || !strings.Contains(w[0], "off") {
		t.Fatalf("backups off: %v", w)
	}
}

func deployedApp(t *testing.T, runner *fakeRunner) (*Engine, *store.Store, store.App) {
	t.Helper()
	ctx := context.Background()
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, err := e.Create(ctx, clusterID, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPlatformBundle(ctx, clusterID, "x"); err != nil {
		t.Fatal(err)
	}
	st.SetAppStatus(ctx, app.ID, store.AppDeployed)
	app, _ = st.App(ctx, app.ID)
	return e, st, app
}

func TestVerifyBackupRecordsTheResult(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 4), out: "FILE db-20261207T020000Z.dump\nTABLE public.users 2\nVERIFIED tables=1 rows=2\n"}
	e, st, app := deployedApp(t, runner)

	if _, err := e.VerifyBackup(ctx, app.ID, "nope", "", false); err == nil {
		t.Fatal("an unknown attachment was accepted")
	}
	if _, err := e.VerifyBackup(ctx, app.ID, "db", "db-x.rdb", false); err == nil {
		t.Fatal("a file of another engine was accepted")
	}
	if _, err := e.VerifyBackup(ctx, app.ID, "db", "", true); err == nil || !strings.Contains(err.Error(), "no offsite") {
		t.Fatalf("offsite without a bucket: %v", err)
	}

	if _, err := e.VerifyBackup(ctx, app.ID, "db", "", false); err != nil {
		t.Fatal(err)
	}
	if err := <-runner.done; err != nil {
		t.Fatal(err)
	}
	shSyntax(t, "verify", runner.scripts[len(runner.scripts)-1])
	script := runner.scripts[len(runner.scripts)-1]
	if !strings.Contains(script, "kind: Job") || !strings.Contains(script, "name: verify-db") || strings.Contains(script, "kubectl delete pvc") {
		t.Fatalf("script:\n%s", script)
	}
	checks, _ := st.BackupChecks(ctx, app.ID)
	if len(checks) != 1 || checks[0].Status != store.CheckOK || checks[0].File != "db-20261207T020000Z.dump" ||
		checks[0].Detail != "tables=1 rows=2" || checks[0].Source != "local" {
		t.Fatalf("checks: %+v", checks)
	}

	// A failed test replaces the result, and is told to the webhook.
	runner.failOn = "kind: Job"
	if _, err := e.VerifyBackup(ctx, app.ID, "db", "", false); err != nil {
		t.Fatal(err)
	}
	<-runner.done
	checks, _ = st.BackupChecks(ctx, app.ID)
	if len(checks) != 1 || checks[0].Status != store.CheckFailed || checks[0].Detail != "boom" {
		t.Fatalf("after a failure: %+v", checks)
	}

	// Nothing to test is not a result.
	runner.failOn, runner.out = "", "SKIPPED there is no backup to test yet\n"
	e2, st2, app2 := deployedApp(t, &fakeRunner{done: make(chan error, 1), out: runner.out})
	if _, err := e2.VerifyBackup(ctx, app2.ID, "cache", "", false); err != nil {
		t.Fatal(err)
	}
	<-e2.runner.(*fakeRunner).done
	if checks, _ := st2.BackupChecks(ctx, app2.ID); len(checks) != 0 {
		t.Fatalf("a skipped test with no backup was recorded: %+v", checks)
	}
}

func TestVerifyDueStartsOnePerClusterAndNotAgainSoon(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 8), out: "FILE db-1.dump\nVERIFIED tables=1 rows=1\n"}
	e, st, app := deployedApp(t, runner)
	now := time.Now()
	tried := map[string]time.Time{}

	e.verifyDue(ctx, tried, now)
	<-runner.done
	if n := len(runner.scripts); n != 1 {
		t.Fatalf("started %d tests, want one per cluster", n)
	}
	// The next one waits for the cluster, which is free again after the first.
	e.verifyDue(ctx, tried, now.Add(time.Minute))
	<-runner.done
	if n := len(runner.scripts); n != 2 {
		t.Fatalf("the second database was not tested: %d", n)
	}
	// Both have a fresh result: nothing is due for a week.
	e.verifyDue(ctx, tried, now.Add(2*time.Minute))
	if n := len(runner.scripts); n != 2 {
		t.Fatalf("tested again at once: %d", n)
	}
	e.verifyDue(ctx, tried, now.Add(verifyEvery+time.Hour))
	<-runner.done
	if n := len(runner.scripts); n != 3 {
		t.Fatalf("not tested again after a week: %d", n)
	}

	// A database that opts out is left alone.
	runner.scripts = nil
	opt := strings.Replace(strings.Replace(sample, "    version: \"16\"\n", "    version: \"16\"\n    backup:\n      no_verify: true\n", 1),
		"    version: \"7\"\n", "    version: \"7\"\n    backup:\n      no_verify: true\n", 1)
	s, _ := spec.Parse([]byte(opt))
	if err := e.Update(ctx, app, s); err != nil {
		t.Fatal(err)
	}
	e.verifyDue(ctx, map[string]time.Time{}, now.Add(3*verifyEvery))
	if len(runner.scripts) != 0 {
		t.Fatalf("a database with no_verify was tested")
	}
	_ = st
}

func TestStaleBackupIsAlertedOnceAndRecovers(t *testing.T) {
	ctx := context.Background()
	e, _, clusterID := newTestEngine(t, &fakeRunner{done: make(chan error, 1)})
	got := make(chan string, 10)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		json.NewDecoder(r.Body).Decode(&m)
		got <- m["text"]
	}))
	defer hook.Close()
	if _, err := e.SetAlerts(ctx, clusterID, hook.URL+"/t"); err != nil {
		t.Fatal(err)
	}
	next := func() string {
		t.Helper()
		select {
		case s := <-got:
			return s
		case <-time.After(3 * time.Second):
			t.Fatal("no alert arrived")
			return ""
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case s := <-got:
			t.Fatalf("unexpected alert: %s", s)
		case <-time.After(200 * time.Millisecond):
		}
	}

	now := time.Now()
	stale := kube.CronJob{Name: "db-backup", Namespace: "app-shop", App: "shop", Schedule: "0 2 * * *",
		Created: now.Add(-30 * 24 * time.Hour), LastSuccess: now.Add(-4 * 24 * time.Hour)}
	healthy := stale
	healthy.LastSuccess = now.Add(-5 * time.Hour)

	e.updateProblems(clusterID, nil, stale)
	quiet() // seen once: it may be a backup that is running late
	e.updateProblems(clusterID, nil, stale)
	if msg := next(); !strings.Contains(msg, "shop") || !strings.Contains(msg, "db") || !strings.Contains(msg, "4 days") {
		t.Fatalf("alert: %q", msg)
	}
	e.updateProblems(clusterID, nil, stale)
	quiet() // told once
	e.updateProblems(clusterID, nil, healthy)
	if msg := next(); !strings.Contains(msg, "Recovered") {
		t.Fatalf("recovery: %q", msg)
	}
}

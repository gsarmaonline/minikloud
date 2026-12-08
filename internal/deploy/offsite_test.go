package deploy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

func validOffsite() Offsite {
	return Offsite{Region: "eu-west-1", Bucket: "my-backups", Prefix: "minikloud/prod", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "s3cr3t/+key"}
}

func TestOffsiteValidate(t *testing.T) {
	if err := validOffsite().Validate(); err != nil {
		t.Fatal(err)
	}
	other := validOffsite()
	other.Region, other.Endpoint = "", "https://s3.example.com"
	if err := other.Validate(); err != nil {
		t.Fatalf("a custom endpoint: %v", err)
	}
	other.Endpoint = "http://minio.minio.svc:9000"
	if err := other.Validate(); err != nil {
		t.Fatalf("an endpoint on a private network: %v", err)
	}
	for name, mod := range map[string]func(*Offsite){
		"no region or endpoint": func(o *Offsite) { o.Region = "" },
		"ftp endpoint":          func(o *Offsite) { o.Endpoint = "ftp://s3.example.com" },
		"endpoint with a path":  func(o *Offsite) { o.Endpoint = "https://s3.example.com/x" },
		"endpoint with quotes":  func(o *Offsite) { o.Endpoint = "https://s3.example.com'" },
		"endpoint with a user":  func(o *Offsite) { o.Endpoint = "https://a:b@s3.example.com" },
		"upper-case bucket":     func(o *Offsite) { o.Bucket = "My-Backups" },
		"short bucket":          func(o *Offsite) { o.Bucket = "ab" },
		"bucket with a slash":   func(o *Offsite) { o.Bucket = "a/b-bucket" },
		"prefix up a level":     func(o *Offsite) { o.Prefix = "a/../b" },
		"prefix with a quote":   func(o *Offsite) { o.Prefix = "a'b" },
		"prefix with a space":   func(o *Offsite) { o.Prefix = "a b" },
		"no access key":         func(o *Offsite) { o.AccessKeyID = "" },
		"key with a space":      func(o *Offsite) { o.AccessKeyID = "AK IA" },
		"no secret":             func(o *Offsite) { o.SecretAccessKey = "" },
		"secret with a newline": func(o *Offsite) { o.SecretAccessKey = "a\nb" },
	} {
		o := validOffsite()
		mod(&o)
		if err := o.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSetOffsiteSealsAndKeepsTheSecret(t *testing.T) {
	ctx := context.Background()
	e, st, clusterID := newTestEngine(t, &fakeRunner{done: make(chan error, 1)})
	if v, _ := e.Offsite(ctx, clusterID); v.Enabled {
		t.Fatal("a new cluster has an offsite target")
	}
	v, err := e.SetOffsite(ctx, clusterID, validOffsite())
	if err != nil || !v.Enabled || v.Bucket != "my-backups" {
		t.Fatalf("set: %+v %v", v, err)
	}
	c, _ := st.Cluster(ctx, clusterID)
	if len(c.Offsite) == 0 || bytes.Contains(c.Offsite, []byte("s3cr3t")) || bytes.Contains(c.Offsite, []byte("my-backups")) {
		t.Fatal("the target is stored in the clear")
	}

	// Changing the bucket without sending the secret keeps the secret.
	change := Offsite{Region: "eu-west-1", Bucket: "other-bucket", AccessKeyID: "AKIAEXAMPLE"}
	if _, err := e.SetOffsite(ctx, clusterID, change); err != nil {
		t.Fatal(err)
	}
	c, _ = st.Cluster(ctx, clusterID)
	o, _ := e.offsiteOf(c)
	if o.Bucket != "other-bucket" || o.SecretAccessKey != "s3cr3t/+key" {
		t.Fatalf("after a change: %+v", o)
	}
	// A first-time target needs a secret.
	e2, _, c2 := newTestEngine(t, &fakeRunner{done: make(chan error, 1)})
	if _, err := e2.SetOffsite(ctx, c2, change); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no secret: %v", err)
	}
	// An empty request turns it off.
	if _, err := e.SetOffsite(ctx, clusterID, Offsite{}); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.Offsite(ctx, clusterID); v.Enabled {
		t.Fatal("still enabled")
	}
}

func TestRenderOffsite(t *testing.T) {
	off := validOffsite()
	plan, err := RenderWith(mustSpec(t, sample), Options{Offsite: &off})
	if err != nil {
		t.Fatal(err)
	}
	base := docs(t, plan.Base)
	sec := find(base, "Secret", "minikloud-offsite")
	data := sec["stringData"].(map[string]any)
	if data["RCLONE_CONFIG_OFFSITE_TYPE"] != "s3" || data["RCLONE_CONFIG_OFFSITE_PROVIDER"] != "AWS" ||
		data["RCLONE_CONFIG_OFFSITE_REGION"] != "eu-west-1" || data["RCLONE_TIMEOUT"] == "" || data["RCLONE_RETRIES"] != "2" || data["RCLONE_CONFIG_OFFSITE_SECRET_ACCESS_KEY"] != "s3cr3t/+key" {
		t.Fatalf("secret: %v", data)
	}
	if strings.Join(plan.Keep["secret-backup"], ",") != "minikloud-offsite" {
		t.Fatalf("keep: %v", plan.Keep)
	}

	cron := find(base, "CronJob", "db-backup")["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	init := cron["initContainers"].([]any)[0].(map[string]any)
	up := cron["containers"].([]any)[0].(map[string]any)
	if init["image"] != "postgres:16" || !strings.Contains(init["command"].([]any)[2].(string), "pg_dump") {
		t.Fatalf("dump step: %v", init)
	}
	script := up["command"].([]any)[2].(string)
	if up["image"] != rcloneImage || !strings.Contains(script, `offsite:my-backups/minikloud/prod/shop/db/`) || !strings.Contains(script, "tail -n +8") {
		t.Fatalf("upload step: %v\n%s", up["image"], script)
	}
	// The uploader only reads the volume, and has the keys, not the database password.
	if up["volumeMounts"].([]any)[0].(map[string]any)["readOnly"] != true || up["envFrom"].([]any)[0].(map[string]any)["secretRef"].(map[string]any)["name"] != "minikloud-offsite" {
		t.Fatalf("uploader mounts: %v", up)
	}

	// Without a target nothing changes: one container, no secret.
	plain, _ := Render(mustSpec(t, sample))
	pb := docs(t, plain.Base)
	if find(pb, "Secret", "minikloud-offsite") != nil || len(plain.Keep["secret-backup"]) != 0 {
		t.Fatal("a secret without a target")
	}
	pc := find(pb, "CronJob", "db-backup")["spec"].(map[string]any)["jobTemplate"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if pc["initContainers"] != nil || len(pc["containers"].([]any)) != 1 {
		t.Fatalf("plain pod: %v", pc)
	}

	// With every backup off there is nothing to upload and no secret.
	offAll := strings.Replace(sample, "    version: \"16\"\n", "    version: \"16\"\n    backup:\n      off: true\n", 1)
	offAll = strings.Replace(offAll, "    version: \"7\"\n", "    version: \"7\"\n    backup:\n      off: true\n", 1)
	none, _ := RenderWith(mustSpec(t, offAll), Options{Offsite: &off})
	if find(docs(t, none.Base), "Secret", "minikloud-offsite") != nil {
		t.Fatal("a secret with no backups")
	}

	// A custom endpoint is a provider of its own.
	custom := off
	custom.Region, custom.Endpoint = "", "https://s3.example.com"
	env, _ := custom.env()
	if env["RCLONE_CONFIG_OFFSITE_PROVIDER"] != "Other" || env["RCLONE_CONFIG_OFFSITE_ENDPOINT"] != "https://s3.example.com" || env["RCLONE_CONFIG_OFFSITE_REGION"] != "" {
		t.Fatalf("custom env: %v", env)
	}
}

// The upload script runs against a fake rclone and a temporary volume: it
// copies the newest backup and deletes the oldest ones in the bucket.
func TestUploadScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	vol := filepath.Join(dir, "backups")
	os.Mkdir(vol, 0o755)
	for i, n := range []string{"db-20261201T020000Z.dump", "db-20261202T020000Z.dump", "db-20261203T020000Z.dump"} {
		p := filepath.Join(vol, n)
		os.WriteFile(p, []byte("x"), 0o644)
		at := time.Now().Add(time.Duration(i-5) * time.Hour)
		os.Chtimes(p, at, at)
	}
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o755)
	log := filepath.Join(dir, "calls")
	os.WriteFile(filepath.Join(bin, "rclone"), []byte(`#!/bin/sh
echo "$@" >> `+log+`
if [ "$1" = lsf ]; then
  printf '%s\n' db-20261128T020000Z.dump db-20261201T020000Z.dump db-20261129T020000Z.dump db-20261203T020000Z.dump
fi
`), 0o755)

	script := strings.ReplaceAll(uploadScript("offsite:b/p/shop/db", "db", ".dump", 2), "/backups", vol)
	cmd := exec.Command(sh, "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	got := string(calls)
	if !strings.Contains(got, "copyto "+filepath.Join(vol, "db-20261203T020000Z.dump")+" offsite:b/p/shop/db/db-20261203T020000Z.dump") {
		t.Errorf("the newest backup was not copied:\n%s", got)
	}
	// Keeping 2 of the 4 in the bucket: the two oldest go.
	for _, gone := range []string{"db-20261128T020000Z.dump", "db-20261129T020000Z.dump"} {
		if !strings.Contains(got, "deletefile offsite:b/p/shop/db/"+gone) {
			t.Errorf("%s was not deleted:\n%s", gone, got)
		}
	}
	for _, kept := range []string{"db-20261201T020000Z.dump", "db-20261203T020000Z.dump"} {
		if strings.Contains(got, "deletefile offsite:b/p/shop/db/"+kept) {
			t.Errorf("%s was deleted", kept)
		}
	}
}

func TestParseBackupsMergesOffsite(t *testing.T) {
	got := parseBackups(`ATT db
FILE db-20261207T020000Z.dump 100 1796600000
REMOTE db-20261207T020000Z.dump 100
REMOTE db-20261201T020000Z.dump 90
REMOTE ../etc/passwd 1
REMOTE db-bad.dump x
`)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	both, remote := got[0], got[1]
	if both.Name != "db-20261207T020000Z.dump" || !both.Local || !both.Offsite || !both.TakenAt.Equal(time.Unix(1796600000, 0)) {
		t.Errorf("in both: %+v", both)
	}
	if remote.Name != "db-20261201T020000Z.dump" || remote.Local || !remote.Offsite || remote.TakenAt.Format("2006-01-02 15:04") != "2026-12-01 02:00" {
		t.Errorf("only in the bucket: %+v", remote)
	}
}

func TestRestoreFetchesFromTheBucket(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 2)}
	e, st, clusterID := newTestEngine(t, runner)
	s, _ := spec.Parse([]byte(sample))
	app, _ := e.Create(ctx, clusterID, s)
	st.SetPlatformBundle(ctx, clusterID, "x")
	st.SetAppStatus(ctx, app.ID, store.AppDeployed)
	file := "db-20261207T020000Z.dump"

	if _, err := e.Restore(ctx, app.ID, "db", file); err != nil {
		t.Fatal(err)
	}
	<-runner.done
	if strings.Contains(runner.scripts[0], "restore-fetch") {
		t.Fatal("a restore fetches from a bucket that is not set")
	}

	if _, err := e.SetOffsite(ctx, clusterID, validOffsite()); err != nil {
		t.Fatal(err)
	}
	runner.scripts = nil
	if _, err := e.Restore(ctx, app.ID, "db", file); err != nil {
		t.Fatal(err)
	}
	<-runner.done
	script := runner.scripts[0]
	if !strings.Contains(script, "rclone copyto 'offsite:my-backups/minikloud/prod/shop/db/"+file+"'") ||
		strings.Index(script, "restore-fetch-db") > strings.Index(script, "--replicas=0") {
		t.Fatalf("the fetch is missing or comes after the processes stop:\n%s", script)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("restore script: %v\n%s", err, out)
		}
	}

	// The listing asks the bucket too.
	runner.scripts = nil
	runner.out = "ATT db\nREMOTE " + file + " 5\n"
	app, _ = st.App(ctx, app.ID)
	files, err := e.Backups(ctx, app)
	if err != nil || len(files) != 1 || !files[0].Offsite || files[0].Local {
		t.Fatalf("listing: %+v %v", files, err)
	}
	if !strings.Contains(runner.scripts[0], "backup-rls-db") || !strings.Contains(runner.scripts[0], "--format") {
		t.Fatalf("no bucket listing:\n%s", runner.scripts[0])
	}
}

func TestOffsiteTestScript(t *testing.T) {
	o := Offsite{Endpoint: "https://s3.example.com", Bucket: "my-bucket", Prefix: "mk", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "s3cr3t/key"}
	script, err := offsiteTestScript(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"rclone copyto /tmp/t", "offsite:my-bucket/mk/.minikloud-test-", "rclone deletefile", "delete job/minikloud-offsite-test secret/minikloud-offsite", "kind: Job", "kind: Secret", "RCLONE_CONFIG_OFFSITE_ENDPOINT: https://s3.example.com"} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("script does not parse: %v\n%s", err, out)
	}
}

func TestTestOffsiteUsesTheStoredSecret(t *testing.T) {
	ctx := context.Background()
	runner := &fakeRunner{done: make(chan error, 1), out: "OK: wrote and deleted a test file\n"}
	e, _, clusterID := newTestEngine(t, runner)
	if _, err := e.SetOffsite(ctx, clusterID, Offsite{Region: "eu-west-1", Bucket: "my-bucket", AccessKeyID: "AKIAEXAMPLE", SecretAccessKey: "stored-secret"}); err != nil {
		t.Fatal(err)
	}
	// A new bucket with the secret left empty is tried with the stored secret.
	res, err := e.TestOffsite(ctx, clusterID, Offsite{Region: "eu-west-1", Bucket: "other-bucket", AccessKeyID: "AKIAEXAMPLE"})
	if err != nil || !res.OK || !strings.Contains(res.Output, "OK") {
		t.Fatalf("test = %+v, err = %v", res, err)
	}
	if s := runner.scripts[0]; !strings.Contains(s, "stored-secret") || !strings.Contains(s, "offsite:other-bucket") {
		t.Errorf("the test did not use the stored secret with the new bucket:\n%s", s)
	}
	// Trying a target does not change the stored one.
	if v, _ := e.Offsite(ctx, clusterID); v.Bucket != "my-bucket" {
		t.Errorf("stored bucket after a test = %q", v.Bucket)
	}
	// A failing job reports its output as a result, not as a server error.
	runner.failOn, runner.out = "rclone copyto", ""
	runner.scripts = nil
	res, err = e.TestOffsite(ctx, clusterID, Offsite{Region: "eu-west-1", Bucket: "my-bucket", AccessKeyID: "AKIAEXAMPLE"})
	if err == nil && res.OK {
		t.Errorf("a failing test reported success: %+v", res)
	}
	if _, err := e.TestOffsite(ctx, clusterID, Offsite{Bucket: "x"}); err == nil {
		t.Error("an invalid target was tried")
	}
}

func TestOffsiteEncryption(t *testing.T) {
	off := Offsite{Region: "eu-west-1", Bucket: "my-bucket", Prefix: "mk", AccessKeyID: "AK", SecretAccessKey: "SK"}
	plain, _ := off.env()
	if _, ok := plain["RCLONE_CONFIG_CRYPTED_TYPE"]; ok || off.path("shop", "db") != "offsite:my-bucket/mk/shop/db" {
		t.Fatalf("an unencrypted target must not have a crypt remote: %v %s", plain, off.path("shop", "db"))
	}

	off.Encrypt = true
	if err := off.Validate(); err == nil {
		t.Fatal("encryption with no password was accepted")
	}
	off.EncryptionPassword = "short"
	if err := off.Validate(); err == nil {
		t.Fatal("a short password was accepted")
	}
	off.EncryptionPassword = "correct horse battery staple"
	if err := off.Validate(); err != nil {
		t.Fatal(err)
	}

	env, err := off.env()
	if err != nil {
		t.Fatal(err)
	}
	if env["RCLONE_CONFIG_CRYPTED_TYPE"] != "crypt" || env["RCLONE_CONFIG_CRYPTED_REMOTE"] != "offsite:my-bucket/mk" {
		t.Fatalf("crypt env: %v", env)
	}
	got, err := reveal(env["RCLONE_CONFIG_CRYPTED_PASSWORD"])
	if err != nil || got != off.EncryptionPassword {
		t.Fatalf("obscured password reveals %q, %v", got, err)
	}
	for k, v := range env {
		if strings.Contains(v, off.EncryptionPassword) {
			t.Errorf("%s holds the password in the clear", k)
		}
	}
	// Every upload, listing and fetch goes through path: none may reach the
	// bucket by the plain remote.
	if p := off.path("shop", "db"); p != "crypted:shop/db" {
		t.Errorf("path = %q", p)
	}
	again, _ := off.env()
	if again["RCLONE_CONFIG_CRYPTED_PASSWORD"] != env["RCLONE_CONFIG_CRYPTED_PASSWORD"] {
		t.Error("the secret changes on every render, so every deploy would rewrite it")
	}
	if !off.view().Encrypt {
		t.Error("the view does not say backups are encrypted")
	}

	script, err := offsiteTestScript(off)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "crypted:.minikloud-test-") || !strings.Contains(script, "Stored in the bucket as") {
		t.Errorf("test script does not go through the crypt remote:\n%s", script)
	}
	if strings.Contains(script, off.EncryptionPassword) {
		t.Error("the password is in the test script in the clear")
	}
}

func TestResolveOffsiteKeepsPassword(t *testing.T) {
	e, st, clusterID := newTestEngine(t, &fakeRunner{done: make(chan error, 1)})
	first := Offsite{Region: "eu-west-1", Bucket: "my-bucket", AccessKeyID: "AK", SecretAccessKey: "SK", Encrypt: true, EncryptionPassword: "correct horse battery staple"}
	if _, err := e.SetOffsite(context.Background(), clusterID, first); err != nil {
		t.Fatal(err)
	}
	c, _ := st.Cluster(context.Background(), clusterID)
	in, err := e.resolveOffsite(c, Offsite{Region: "eu-west-1", Bucket: "bucket-two", AccessKeyID: "AK", Encrypt: true})
	if err != nil || in.EncryptionPassword != first.EncryptionPassword || in.SecretAccessKey != "SK" {
		t.Fatalf("blank password did not keep the stored one: %+v %v", in, err)
	}
	in, err = e.resolveOffsite(c, Offsite{Region: "eu-west-1", Bucket: "my-bucket", AccessKeyID: "AK", Encrypt: false, EncryptionPassword: "left over in the form"})
	if err != nil || in.EncryptionPassword != "" {
		t.Fatalf("turning encryption off kept a password: %+v %v", in, err)
	}
}

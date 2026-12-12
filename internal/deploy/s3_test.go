package deploy

import (
	"testing"
)

const withBucket = `
name: shop
services:
  web:
    image: nginx:1.27
    port: 80
attachments:
  files:
    engine: s3
    version: 1.0.7
`

func TestRenderS3(t *testing.T) {
	s := mustSpec(t, withBucket)
	f := s.Attachments["files"]
	if f.Username != "app" || f.Database != "shop" || len(f.Password) < 8 {
		t.Fatalf("s3 defaults: %+v", f)
	}
	plan, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	base := docs(t, plan.Base)
	for _, kind := range []string{"StatefulSet", "Service", "Secret"} {
		name := "files"
		if kind == "Secret" {
			name = "files-credentials"
		}
		if find(base, kind, name) == nil {
			t.Errorf("no %s %s", kind, name)
		}
	}
	// Objects are not dumped, so there is nothing to back up.
	if find(base, "CronJob", "files-backup") != nil || find(base, "PersistentVolumeClaim", "files-backups") != nil {
		t.Error("s3 has a backup job")
	}
	set := find(base, "StatefulSet", "files")
	c := set["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	if c["image"] != "rustfs/rustfs:1.0.7" {
		t.Fatalf("container: %v", c)
	}
	pod := set["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	side := pod["containers"].([]any)
	if len(side) != 2 || side[1].(map[string]any)["name"] != "bucket" || pod["securityContext"].(map[string]any)["fsGroup"] != 10001 {
		t.Fatalf("pod: %v", pod)
	}
	env := find(base, "Secret", "app-env")["stringData"].(map[string]any)
	if env["FILES_ENDPOINT"] != "http://files:9000" || env["FILES_BUCKET"] != "shop" ||
		env["FILES_ACCESS_KEY"] != "app" || env["FILES_SECRET_KEY"] != f.Password {
		t.Fatalf("app-env: %v", env)
	}
	if _, _, on := f.BackupPolicy(); on {
		t.Error("s3 is backed up")
	}
}

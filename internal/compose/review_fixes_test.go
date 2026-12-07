package compose

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hostFile writes a file outside any upload, as a stand-in for a file on the
// minikloud host that an uploaded compose file must not be able to read.
func hostFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEnvFileOutsideUploadIsNotRead(t *testing.T) {
	path := hostFile(t, "creds.env", "STOLEN=host-secret\n")
	got := convert(t, Input{Name: "x", Files: []File{file("compose.yaml", `
services:
  web:
    image: nginx
    env_file: `+path+`
    environment:
      KEEP: "1"
`)}})
	web := got.Spec.Services["web"]
	if _, ok := web.Config["STOLEN"]; ok {
		t.Fatalf("host env file was read: %v", web.Config)
	}
	if _, ok := web.Secrets["STOLEN"]; ok {
		t.Fatalf("host env file was read: %v", web.Secrets)
	}
	if web.Config["KEEP"] != "1" {
		t.Fatalf("own environment lost: %v", web.Config)
	}
	f := mustFinding(t, got.Findings, "web", "env_file", Unsupported)
	if !f.Blocker {
		t.Fatalf("outside env file is not a blocker: %+v", f)
	}
	if got.Deployable() == nil {
		t.Fatal("import with an outside env file is deployable")
	}
}

func TestEnvFileInsideUploadIsRead(t *testing.T) {
	got := convert(t, Input{
		Name:  "x",
		Files: []File{file("compose.yaml", "services:\n  web:\n    image: nginx\n    env_file: conf/app.env\n")},
		Extra: map[string][]byte{"conf/app.env": []byte("MODE=prod\n")},
	})
	if got.Spec.Services["web"].Config["MODE"] != "prod" {
		t.Fatalf("uploaded env file not read: %v", got.Spec.Services["web"].Config)
	}
}

func TestExtendsOutsideUploadIsRefused(t *testing.T) {
	path := hostFile(t, "base.yaml", "services:\n  base:\n    image: nginx\n    environment: {LEAKED: yes}\n")
	for _, ref := range []string{path, "../" + filepath.Base(path)} {
		_, err := Convert(context.Background(), Input{Name: "x", Files: []File{file("compose.yaml", `
services:
  web:
    extends:
      file: `+ref+`
      service: base
`)}})
		if err == nil || !strings.Contains(err.Error(), "outside the upload") {
			t.Fatalf("extends %s: err = %v", ref, err)
		}
	}
}

func TestIncludeIsABlocker(t *testing.T) {
	path := hostFile(t, "other.yaml", "services:\n  leak:\n    image: nginx\n")
	got := convert(t, Input{Name: "x", Files: []File{file("compose.yaml", `
include:
  - `+path+`
services:
  web:
    image: nginx
`)}})
	if _, ok := got.Spec.Services["leak"]; ok {
		t.Fatal("included host file was loaded")
	}
	if f := mustFinding(t, got.Findings, "", "include", Unsupported); !f.Blocker {
		t.Fatalf("include is not a blocker: %+v", f)
	}
}

func TestShellHealthCheckRunsThroughSh(t *testing.T) {
	got := convert(t, Input{Name: "x", Files: []File{file("compose.yaml", `
services:
  a:
    image: example/a
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U app || exit 1"]
  b:
    image: example/b
    healthcheck:
      test: pg_isready -U app
  c:
    image: example/c
    healthcheck:
      test: ["CMD", "pg_isready", "-U", "app"]
`)}})
	want := map[string][]string{
		"a": {"sh", "-c", "pg_isready -U app || exit 1"},
		"b": {"sh", "-c", "pg_isready -U app"},
		"c": {"pg_isready", "-U", "app"},
	}
	for name, cmd := range want {
		if h := got.Spec.Services[name].Health; h == nil || !slices.Equal(h.Command, cmd) {
			t.Errorf("%s health = %+v, want %q", name, h, cmd)
		}
	}
}

func TestRenamedServiceHostnamesAreRewritten(t *testing.T) {
	got := convert(t, Input{
		Name: "x",
		Files: []File{file("compose.yaml", `
services:
  my_db:
    image: postgres:16
    environment: {POSTGRES_PASSWORD: pw}
  api_server:
    image: example/api
    expose: ["8000"]
  web:
    image: example/web
    ports: ["80:80"]
    command: ["serve", "--upstream=http://api_server:8000"]
    environment:
      DATABASE_URL: postgres://postgres:pw@my_db:5432/postgres
      DB_HOST: my_db
      OTHER: my_db_backup
      DOMAIN: cache.my_db
    volumes: ["./nginx.conf:/etc/nginx/nginx.conf"]
`)},
		Extra: map[string][]byte{"nginx.conf": []byte("upstream api { server api_server:8000; }\n")},
	})
	web := got.Spec.Services["web"]
	if v := web.Secrets["DATABASE_URL"]; v != "postgres://postgres:pw@my-db:5432/postgres" {
		t.Errorf("DATABASE_URL = %q", v)
	}
	if v := web.Config["DB_HOST"]; v != "my-db" {
		t.Errorf("DB_HOST = %q", v)
	}
	if v := web.Config["OTHER"]; v != "my_db_backup" {
		t.Errorf("a longer name was rewritten: OTHER = %q", v)
	}
	if v := web.Config["DOMAIN"]; v != "cache.my_db" {
		t.Errorf("a domain part was rewritten: DOMAIN = %q", v)
	}
	if v := web.Command[1]; v != "--upstream=http://api-server:8000" {
		t.Errorf("command = %q", web.Command)
	}
	if len(web.Files) != 1 || !strings.Contains(web.Files[0].Content, "server api-server:8000;") {
		t.Errorf("file = %+v", web.Files)
	}
	if got.Deployable() != nil {
		t.Errorf("deployable: %v", got.Deployable())
	}
	var hosts int
	for _, f := range got.Findings {
		if f.Service == "web" && strings.HasPrefix(f.Summary, "Hostname ") {
			hosts++
		}
	}
	if hosts != 4 {
		t.Errorf("want 4 hostname findings, got %d:\n%s", hosts, formatFindings(got.Findings))
	}
}

func TestNamedVolumeOnAppServiceIsABlocker(t *testing.T) {
	got := convert(t, Input{Name: "x", Files: []File{file("compose.yaml", `
services:
  mongo:
    image: mongo:7
    volumes: ["mongodata:/data/db"]
  web:
    image: example/web
    volumes: ["/app/node_modules"]
volumes:
  mongodata: {}
`)}})
	if f := mustFinding(t, got.Findings, "mongo", "volumes", Unsupported); !f.Blocker {
		t.Fatalf("named volume is not a blocker: %+v", f)
	}
	if f := mustFinding(t, got.Findings, "web", "volumes", Changed); f.Blocker {
		t.Fatalf("anonymous volume is a blocker: %+v", f)
	}
	if got.Deployable() == nil {
		t.Fatal("app with a named volume is deployable")
	}
}

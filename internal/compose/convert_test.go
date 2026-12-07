package compose

import (
	"context"
	"strings"
	"testing"

	"minikloud/internal/spec"
)

func TestShopCompose(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    image: ghcr.io/acme/shop:1.4
    command: ["./server"]
    ports: ["8080:8080"]
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/healthz"]
    environment:
      LOG_LEVEL: info
      API_TOKEN: secret
      DATABASE_URL: postgres://shop:s3cret@db:5432/shop
    depends_on:
      db:
        condition: service_healthy
      worker:
        condition: service_started
    deploy:
      replicas: 2
      resources:
        limits:
          cpus: "0.5"
          memory: 512M
  worker:
    image: ghcr.io/acme/shop:1.4
    command: ["./worker"]
    expose: ["9090"]
  db:
    image: postgres:16
    environment:
      POSTGRES_USER: shop
      POSTGRES_PASSWORD: s3cret
      POSTGRES_DB: shop
    volumes: ["pgdata:/var/lib/postgresql/data"]
  cache:
    image: redis:7
volumes:
  pgdata:
`)}})

	if err := got.Spec.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := got.Deployable(); err != nil {
		t.Fatal(err)
	}
	web := got.Spec.Services["web"]
	if web.Kind() != spec.KindWeb || web.Port != 8080 || web.Replicas != 2 || web.Size != spec.SizeSmall {
		t.Fatalf("web %#v", web)
	}
	if web.Health == nil || web.Health.Path != "/healthz" || len(web.Command) != 1 {
		t.Fatalf("web health/command %#v", web)
	}
	if web.Config["LOG_LEVEL"] != "info" || web.Secrets["API_TOKEN"] != "secret" {
		t.Fatalf("web env %#v %#v", web.Config, web.Secrets)
	}
	if web.Secrets["DATABASE_URL"] == "" {
		t.Fatal("DATABASE_URL was not kept as a secret")
	}
	if len(web.DependsOn) != 1 || web.DependsOn[0] != "worker" {
		t.Fatalf("depends_on %#v", web.DependsOn)
	}
	worker := got.Spec.Services["worker"]
	if worker.Kind() != spec.KindWorker || worker.Port != 0 || len(worker.Expose) != 1 || worker.Expose[0] != 9090 {
		t.Fatalf("worker %#v", worker)
	}
	db := got.Spec.Attachments["db"]
	if db.Engine != spec.EnginePostgres || db.Version != "16" || db.Username != "shop" || db.Password != "s3cret" || db.Database != "shop" {
		t.Fatalf("db %#v", db)
	}
	cache := got.Spec.Attachments["cache"]
	if cache.Engine != spec.EngineRedis || cache.Version != "7" || cache.Password != "" {
		t.Fatalf("cache %#v", cache)
	}
	if _, ok := got.Spec.Services["db"]; ok {
		t.Fatal("database was kept as a service")
	}

	mustFinding(t, got.Findings, "db", "volumes", Changed)
	mustFinding(t, got.Findings, "db", "ports", Mapped)
	mustFinding(t, got.Findings, "web", "depends_on", Changed)
	mustFinding(t, got.Findings, "web", "environment", Changed)
	mustFinding(t, got.Findings, "web", "deploy.replicas", Mapped)
	mustFinding(t, got.Findings, "web", "deploy.resources", Mapped)
	mustFinding(t, got.Findings, "worker", "ports", Mapped)
	mustFinding(t, got.Findings, "cache", "environment", Mapped)

	out, err := spec.Marshal(got.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spec.Parse(out); err != nil {
		t.Fatalf("converted spec does not parse: %v\n%s", err, out)
	}
	pub, err := spec.MarshalPublic(got.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pub), "s3cret") || strings.Contains(string(pub), "API_TOKEN: secret") {
		t.Fatalf("public spec leaked a secret:\n%s", pub)
	}
}

func TestBuildNeedsAnImage(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    build: .
    ports: ["80:80"]
`)}})
	if got.Spec.Services["web"].Image != "" {
		t.Fatalf("image %q", got.Spec.Services["web"].Image)
	}
	mustFinding(t, got.Findings, "web", "build", NeedsInput)
	if err := got.Deployable(); err == nil {
		t.Fatal("deployable without an image")
	}
}

func TestBuildIgnoredWhenImageIsSet(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    image: ghcr.io/acme/shop:1
    build: .
    ports: ["80:80"]
`)}})
	if got.Spec.Services["web"].Image != "ghcr.io/acme/shop:1" {
		t.Fatalf("image %q", got.Spec.Services["web"].Image)
	}
	f := mustFinding(t, got.Findings, "web", "build", Changed)
	if !strings.Contains(f.Summary, "ghcr.io/acme/shop:1") {
		t.Fatal(f.Summary)
	}
}

func TestBlockersAreNotDropped(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    image: nginx
    ports: ["80:80"]
    privileged: true
    network_mode: host
    devices: ["/dev/ttyUSB0:/dev/ttyUSB0"]
    cap_add: ["SYS_ADMIN"]
    volumes: ["data:/var/lib/data"]
volumes:
  data:
`)}})
	if _, ok := got.Spec.Services["web"]; !ok {
		t.Fatal("blocked service was removed from the spec")
	}
	for _, field := range []string{"privileged", "network_mode", "devices", "cap_add"} {
		f := mustFinding(t, got.Findings, "web", field, Unsupported)
		if !f.Blocker {
			t.Fatalf("%s is not a blocker", field)
		}
	}
	vol := mustFinding(t, got.Findings, "web", "volumes", Unsupported)
	if vol.Blocker {
		t.Fatal("a named volume blocked the import")
	}
	if err := got.Deployable(); err == nil {
		t.Fatal("deployable with blockers")
	}
}

func TestMySQLIsRecognizedAndNotProvisionable(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    image: nginx
    ports: ["80:80"]
  db:
    image: mysql:8.0
    environment:
      MYSQL_ROOT_PASSWORD: rootpw
`)}})
	db := got.Spec.Attachments["db"]
	if db.Engine != spec.EngineMySQL || db.Version != "8" || db.Username != "root" || db.Password != "rootpw" {
		t.Fatalf("db %#v", db)
	}
	f := mustFinding(t, got.Findings, "db", "image", Unsupported)
	if !f.Blocker {
		t.Fatal(f)
	}
	if err := got.Deployable(); err == nil {
		t.Fatal("mysql was deployable")
	}
}

func TestBitnamiPostgresAndRedisPassword(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  db:
    image: bitnami/postgresql:16
    environment:
      POSTGRES_PASSWORD: s3cret
  cache:
    image: redis:7-alpine
    command: ["redis-server", "--requirepass", "s3cret"]
  web:
    image: nginx
    ports: ["80:80"]
`)}})
	if got.Spec.Attachments["db"].Engine != spec.EnginePostgres || got.Spec.Attachments["db"].Version != "16" {
		t.Fatalf("db %#v", got.Spec.Attachments["db"])
	}
	if got.Spec.Attachments["cache"].Password != "s3cret" {
		t.Fatalf("cache %#v", got.Spec.Attachments["cache"])
	}
	mustFinding(t, got.Findings, "cache", "command", Changed)
}

func TestEnvInterpolationExtendsAndConfigFile(t *testing.T) {
	got := convert(t, Input{
		Env: map[string]string{"TAG": "9"},
		Files: []File{file("compose.yml", `
name: shop
services:
  web:
    extends:
      file: base.yml
      service: app
    ports: ["${PORT}:8080"]
    volumes: ["./nginx.conf:/etc/nginx/nginx.conf:ro"]
`)},
		Extra: map[string][]byte{
			".env":       []byte("TAG=1.4\nPORT=8080\n"),
			"base.yml":   []byte("services:\n  app:\n    image: ghcr.io/acme/shop:${TAG}\n    environment:\n      LOG_LEVEL: info\n"),
			"nginx.conf": []byte("server {}\n"),
		},
	})
	web := got.Spec.Services["web"]
	if web.Image != "ghcr.io/acme/shop:9" || web.Port != 8080 {
		t.Fatalf("web %#v", web)
	}
	if web.Config["LOG_LEVEL"] != "info" {
		t.Fatalf("config %#v", web.Config)
	}
	if len(web.Files) != 1 || web.Files[0].Path != "/etc/nginx/nginx.conf" || web.Files[0].Content != "server {}\n" {
		t.Fatalf("files %#v", web.Files)
	}
	mustFinding(t, got.Findings, "", "env_file", Mapped)
	mustFinding(t, got.Findings, "web", "volumes", Changed)
	if err := got.Deployable(); err != nil {
		t.Fatal(err)
	}
}

func TestMissingVariableAndEnvFile(t *testing.T) {
	got, err := Convert(context.Background(), Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    image: ghcr.io/acme/shop:${TAG:?set the tag}
`)}})
	if err != nil {
		t.Fatal(err)
	}
	f := mustFinding(t, got.Findings, "", "environment", NeedsInput)
	if !strings.Contains(f.Summary, "TAG") {
		t.Fatal(f.Summary)
	}

	got, err = Convert(context.Background(), Input{Files: []File{file("compose.yml", `
name: shop
services:
  web:
    image: nginx
    env_file: [missing.env]
`)}})
	if err != nil {
		t.Fatal(err)
	}
	mustFinding(t, got.Findings, "", "env_file", NeedsInput)
}

func TestProfilesJobsAndNames(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: my_shop
services:
  web_api:
    image: nginx
    ports: ["80:80"]
    profiles: ["debug"]
jobs:
  cleanup:
    image: ghcr.io/acme/shop:1
    command: ["./cleanup"]
    triggers:
      schedule: ["0 3 * * *"]
  once:
    image: nginx
    triggers:
      manual: true
`)}})
	if got.Spec.Name != "my-shop" {
		t.Fatalf("name %q", got.Spec.Name)
	}
	if _, ok := got.Spec.Services["web-api"]; !ok {
		t.Fatalf("services %#v", got.Spec.Services)
	}
	cleanup := got.Spec.Services["cleanup"]
	if cleanup.Kind() != spec.KindCron || cleanup.Schedule != "0 3 * * *" || cleanup.Replicas != 1 {
		t.Fatalf("cleanup %#v", cleanup)
	}
	if _, ok := got.Spec.Services["once"]; ok {
		t.Fatal("one-off job was imported")
	}
	mustFinding(t, got.Findings, "web-api", "profiles", Changed)
	mustFinding(t, got.Findings, "web-api", "name", Changed)
	mustFinding(t, got.Findings, "", "name", Changed)
	mustFinding(t, got.Findings, "once", "schedule", Unsupported)
	if err := got.Deployable(); err != nil {
		t.Fatal(err)
	}
}

func TestUnnamedProject(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
services:
  web:
    image: nginx
    ports: ["80:80"]
`)}})
	if got.Spec.Name != "" {
		t.Fatalf("name %q", got.Spec.Name)
	}
	mustFinding(t, got.Findings, "", "name", NeedsInput)
	if err := got.Deployable(); err == nil {
		t.Fatal("unnamed app was deployable")
	}
}

func TestInvalidComposeAndEscapingPath(t *testing.T) {
	_, err := Convert(context.Background(), Input{Files: []File{file("compose.yml", "services: [")}})
	if err == nil {
		t.Fatal("accepted invalid YAML")
	}
	_, err = Convert(context.Background(), Input{
		Files: []File{file("compose.yml", "name: shop\nservices:\n  web:\n    image: nginx\n")},
		Extra: map[string][]byte{"../secret": []byte("no")},
	})
	if err == nil {
		t.Fatal("accepted a path outside the upload")
	}
}

func TestPostgresWithoutPassword(t *testing.T) {
	got := convert(t, Input{Files: []File{file("compose.yml", `
name: shop
services:
  db:
    image: postgres:16-alpine
  web:
    image: nginx
    ports: ["80:80"]
`)}})
	db := got.Spec.Attachments["db"]
	if db.Version != "16" || db.Username != "postgres" || db.Database != "postgres" || db.Password != "" {
		t.Fatalf("db %#v", db)
	}
	f := mustFinding(t, got.Findings, "db", "environment", Changed)
	if !strings.Contains(f.Reason, "generate") {
		t.Fatal(f.Reason)
	}
}

func convert(t *testing.T, in Input) Result {
	t.Helper()
	got, err := Convert(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func file(name, content string) File {
	return File{Name: name, Content: []byte(strings.TrimSpace(content) + "\n")}
}

func mustFinding(t *testing.T, findings []Finding, service, field string, want Disposition) Finding {
	t.Helper()
	for _, f := range findings {
		if f.Service == service && f.Field == field && f.Disposition == want {
			return f
		}
	}
	t.Fatalf("no %s finding for service %q field %q in:\n%s", want, service, field, formatFindings(findings))
	return Finding{}
}

func formatFindings(findings []Finding) string {
	var b strings.Builder
	for _, f := range findings {
		b.WriteString(string(f.Disposition))
		b.WriteString(" ")
		b.WriteString(f.Service)
		b.WriteString(" ")
		b.WriteString(f.Field)
		b.WriteString(": ")
		b.WriteString(f.Summary)
		b.WriteByte('\n')
	}
	return b.String()
}

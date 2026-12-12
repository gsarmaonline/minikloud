package spec

import (
	"fmt"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	in := []byte(`
name: shop
services:
  web:
    image: ghcr.io/acme/shop:1
    command: ["./server"]
    port: 8080
    health:
      path: /healthz
    replicas: 2
    config:
      LOG_LEVEL: info
    secrets:
      API_TOKEN: secret
  cleanup:
    image: ghcr.io/acme/shop:1
    command: ["./cleanup"]
    schedule: "0 3 * * *"
attachments:
  db:
    engine: postgres
    version: 16
    username: shop
    password: s3cret
    database: shop
  cache:
    engine: redis
    version: "7"
release: ["./migrate"]
`)
	got, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Services["web"].Kind() != KindWeb {
		t.Fatalf("web kind %s", got.Services["web"].Kind())
	}
	if got.Services["cleanup"].Kind() != KindCron {
		t.Fatalf("cleanup kind %s", got.Services["cleanup"].Kind())
	}
	if got.Services["web"].Replicas != 2 || got.Services["cleanup"].Replicas != 1 {
		t.Fatalf("replicas were not defaulted: %#v", got.Services)
	}
	if got.Services["cleanup"].Size != SizeSmall {
		t.Fatalf("size %s", got.Services["cleanup"].Size)
	}
	if got.Attachments["db"].Version != "16" || got.Attachments["db"].Password != "s3cret" {
		t.Fatalf("attachment %#v", got.Attachments["db"])
	}
	if err := got.Ready(); err != nil {
		t.Fatal(err)
	}

	out, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := Marshal(again)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(out2) {
		t.Fatalf("marshal is not stable\n%s\n%s", out, out2)
	}

	pub, err := MarshalPublic(got)
	if err != nil {
		t.Fatal(err)
	}
	text := string(pub)
	if strings.Contains(text, "s3cret") || strings.Contains(text, "API_TOKEN: secret") {
		t.Fatalf("public spec contains a secret value:\n%s", text)
	}
	if !strings.Contains(text, "API_TOKEN") || !strings.Contains(text, "username: shop") {
		t.Fatalf("public spec dropped the names:\n%s", text)
	}
}

func TestValidate(t *testing.T) {
	s := Spec{
		Name: "Shop",
		Services: map[string]Service{
			"web": {
				Image:     "nginx",
				Replicas:  1,
				Size:      SizeSmall,
				Port:      80,
				Health:    &Health{Path: "healthz", Command: []string{"true"}},
				DependsOn: []string{"web"},
			},
			"other": {Replicas: 1, Size: "huge", Schedule: "nightly"},
		},
		Attachments: map[string]Attachment{
			"web": {Engine: "oracle", Version: "latest"},
		},
		Config:  map[string]string{"1BAD": "x"},
		Secrets: map[string]string{"1BAD": "y"},
	}
	err := s.Validate()
	if err == nil {
		t.Fatal("expected problems")
	}
	text := err.Error()
	for _, want := range []string{
		"name",
		"health",
		"depends on itself",
		"unknown size",
		"schedule",
		"same name as an attachment",
		"unknown engine",
		"version",
		"both config and a secret",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("error %q does not mention %q", text, want)
		}
	}
}

func TestReady(t *testing.T) {
	s := Spec{
		Name: "shop",
		Services: map[string]Service{
			"web": {Replicas: 1, Size: SizeSmall, Port: 80},
		},
		Attachments: map[string]Attachment{
			"db": {Engine: EngineMySQL},
		},
	}
	err := s.Ready()
	if err == nil {
		t.Fatal("expected not ready")
	}
	text := err.Error()
	if !strings.Contains(text, "no image") || !strings.Contains(text, "not available") || !strings.Contains(text, "no version") {
		t.Fatalf("ready: %s", text)
	}
}

func TestDependencyCycle(t *testing.T) {
	s := Spec{
		Name: "shop",
		Services: map[string]Service{
			"a": {Replicas: 1, Size: SizeSmall, Image: "nginx", DependsOn: []string{"b"}},
			"b": {Replicas: 1, Size: SizeSmall, Image: "nginx", DependsOn: []string{"a"}},
		},
	}
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatal(err)
	}
}

func TestNearestSize(t *testing.T) {
	cases := []struct {
		milli  int
		memory int64
		size   Size
		exact  bool
	}{
		{500, 512 << 20, SizeSmall, true},
		{1000, 1 << 30, SizeMedium, true},
		{2000, 2 << 30, SizeLarge, true},
		{0, 0, SizeSmall, true},
		{0, 512 << 20, SizeSmall, true},
		{100, 128 << 20, SizeSmall, false},
		{1500, 1536 << 20, SizeLarge, false},
		{3000, 4 << 30, SizeLarge, false},
	}
	for _, tc := range cases {
		size, exact := NearestSize(tc.milli, tc.memory)
		if size != tc.size || exact != tc.exact {
			t.Errorf("NearestSize(%d, %d) = %s, %v; want %s, %v", tc.milli, tc.memory, size, exact, tc.size, tc.exact)
		}
	}
}

func TestUnknownField(t *testing.T) {
	_, err := Parse([]byte("name: shop\nextra: true\n"))
	if err == nil {
		t.Fatal("accepted an unknown field")
	}
}

func TestDomains(t *testing.T) {
	const base = `
name: shop
services:
  web:
    image: x
    port: 80
    domains: [%s]
  other:
    image: x
    port: 81
    domains: [%s]
`
	for _, tc := range []struct{ web, other, want string }{
		{"shop.example.com", "api.example.com", ""},
		{"Shop.example.com", "", "not a lowercase host name"},
		{"localhost", "", "not a lowercase host name"},
		{"a.example.com", "a.example.com", "used by services"},
		{"-a.example.com", "", "not a lowercase host name"},
	} {
		s, err := Parse([]byte(fmt.Sprintf(base, tc.web, tc.other)))
		if err != nil {
			t.Fatal(err)
		}
		err = s.Validate()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%q %q: %v, want %q", tc.web, tc.other, err, tc.want)
		}
	}
	s, _ := Parse([]byte("name: a\nservices:\n  w:\n    image: x\n    domains: [a.example.com]\n"))
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "no port") {
		t.Errorf("domain without a port: %v", err)
	}
}

func TestBackupPolicy(t *testing.T) {
	parse := func(text string) Spec {
		t.Helper()
		s, err := Parse([]byte("name: a\nattachments:\n  db:\n    engine: postgres\n    version: \"16\"\n" + text))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	sched, keep, on := parse("").Attachments["db"].BackupPolicy()
	if sched != DefaultBackupSchedule || keep != DefaultBackupKeep || !on {
		t.Fatalf("defaults: %q %d %v", sched, keep, on)
	}
	sched, keep, on = parse("    backup:\n      schedule: \"30 4 * * 1\"\n      keep: 3\n").Attachments["db"].BackupPolicy()
	if sched != "30 4 * * 1" || keep != 3 || !on {
		t.Fatalf("custom: %q %d %v", sched, keep, on)
	}
	if _, _, on := parse("    backup:\n      off: true\n").Attachments["db"].BackupPolicy(); on {
		t.Fatal("off was ignored")
	}
	if _, _, on := (Attachment{Engine: EngineMySQL}).BackupPolicy(); on {
		t.Fatal("an engine minikloud cannot create is backed up")
	}
	for _, bad := range []string{"    backup:\n      schedule: nightly\n", "    backup:\n      keep: -1\n", "    backup:\n      keep: 400\n"} {
		if err := parse(bad).Validate(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	// A spec with a backup block survives a round trip.
	out, err := Marshal(parse("    backup:\n      keep: 3\n"))
	if err != nil || !strings.Contains(string(out), "keep: 3") {
		t.Fatalf("marshal: %v\n%s", err, out)
	}
}

func TestResourcesAreChecked(t *testing.T) {
	ok := Spec{Name: "shop", Resources: map[string]Resource{
		"uploads": {Kind: "bucket", Vars: map[string]string{"region": "eu-west-1"}, Expose: map[string]string{"BUCKET": "bucket"}},
		"db":      {Kind: "postgres", Expose: map[string]string{"DATABASE_URL": "url"}},
	}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := Spec{Name: "shop",
		Attachments: map[string]Attachment{"cache": {Engine: EngineRedis}},
		Config:      map[string]string{"BUCKET": "x"},
		Resources: map[string]Resource{
			"cache": {Kind: "bucket"},
			"q":     {Kind: "queue"},
			"b":     {Kind: "bucket", Vars: map[string]string{"Bad-Name": "x"}, Expose: map[string]string{"BUCKET": "bucket", "1x": "y", "E": ""}},
			"c":     {Kind: "bucket", Expose: map[string]string{"E": "bucket"}},
		}}
	err := bad.Validate()
	if err == nil {
		t.Fatal("valid")
	}
	for _, want := range []string{
		"same name as an attachment", `unknown kind "queue"`, `variable "Bad-Name"`,
		`"1x", which is not a variable name`, `exposes nothing to "E"`,
		`exposes "BUCKET", which is also config`, `variable "E" is given by resources "b" and "c"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestAnEnvironmentChangesAResourcesInputs(t *testing.T) {
	s := Spec{Name: "shop", Resources: map[string]Resource{
		"db": {Kind: "postgres", Vars: map[string]string{"size": "small", "region": "eu-west-1"}},
	}, Envs: map[string]Override{
		"prod": {Resources: map[string]ResourceOverride{"db": {Vars: map[string]string{"size": "large"}}}},
	}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	prod, dev := s.ForEnv("prod"), s.ForEnv("dev")
	if v := prod.Resources["db"].Vars; v["size"] != "large" || v["region"] != "eu-west-1" {
		t.Fatalf("prod: %v", v)
	}
	if dev.Resources["db"].Vars["size"] != "small" || s.Resources["db"].Vars["size"] != "small" {
		t.Fatal("the app's own inputs changed")
	}
	s.Envs["prod"] = Override{Resources: map[string]ResourceOverride{"cache": {Vars: map[string]string{"Bad": "x"}}}}
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), `resource "cache", which the app does not have`) || !strings.Contains(err.Error(), `variable "Bad"`) {
		t.Fatalf("%v", err)
	}
}

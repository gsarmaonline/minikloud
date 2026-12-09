package spec

import (
	"strings"
	"testing"
)

const envApp = `name: shop
config: {LOG: info, MODE: plain}
secrets: {KEY: base}
services:
  web:
    build: {repo: "https://example.com/shop.git", ref: main}
    port: 8000
    replicas: 1
    domains: [shop.example.com]
    config: {FEATURE: off}
envs:
  dev:
    services:
      web: {replicas: 1, domains: [dev.example.com], config: {FEATURE: on}}
  prod:
    config: {LOG: warn}
    secrets: {MODE: sealed, KEY: prodkey}
    services:
      web: {image: "ghcr.io/shop/web:1.4", replicas: 3, size: large}
`

func TestForEnv(t *testing.T) {
	s, err := Parse([]byte(envApp))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	dev := s.ForEnv("dev")
	if dev.Envs != nil || dev.Services["web"].Domains[0] != "dev.example.com" || dev.Services["web"].Config["FEATURE"] != "on" ||
		dev.Services["web"].Build == nil {
		t.Errorf("dev: %+v", dev.Services["web"])
	}
	prod := s.ForEnv("prod")
	w := prod.Services["web"]
	if w.Image != "ghcr.io/shop/web:1.4" || w.Build != nil || w.Replicas != 3 || w.Size != SizeLarge || w.Domains[0] != "shop.example.com" {
		t.Errorf("prod web: %+v", w)
	}
	// A name moves between config and secrets instead of being both.
	if _, still := prod.Config["MODE"]; still || prod.Secrets["MODE"] != "sealed" || prod.Config["LOG"] != "warn" || prod.Secrets["KEY"] != "prodkey" {
		t.Errorf("prod vars: %v %v", prod.Config, prod.Secrets)
	}
	// The base is not touched, and an unknown environment is the base.
	if s.Services["web"].Replicas != 1 || s.Secrets["KEY"] != "base" || s.Config["MODE"] != "plain" {
		t.Error("ForEnv changed the spec it was called on")
	}
	if other := s.ForEnv("qa"); other.Services["web"].Replicas != 1 || other.Envs != nil {
		t.Errorf("qa: %+v", other)
	}
}

func TestEnvsValidation(t *testing.T) {
	for name, tc := range map[string]struct{ env, want string }{
		"unknown service":   {"  qa:\n    services:\n      api: {replicas: 2}\n", `unknown service "api"`},
		"image and ref":     {"  qa:\n    services:\n      web: {image: x, ref: y}\n", "both image and ref"},
		"ref without build": {"  qa:\n    services:\n      db2: {ref: y}\n", "unknown service"},
		"bad name":          {"  Q_A:\n    config: {A: b}\n", "DNS label"},
		"bad resolved":      {"  qa:\n    services:\n      web: {domains: [shop.example.com, shop.example.com]}\n", "environment qa"},
	} {
		text := "name: shop\nservices:\n  web: {image: nginx, port: 80, domains: [shop.example.com]}\nenvs:\n" + tc.env
		s, err := Parse([]byte(text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		err = s.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	s, _ := Parse([]byte("name: shop\nservices:\n  web: {image: nginx}\nenvs:\n  qa:\n    services:\n      web: {ref: v2}\n"))
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "no build") {
		t.Errorf("ref on an image service: %v", err)
	}
}

func TestPublicHidesEnvironmentSecrets(t *testing.T) {
	s, _ := Parse([]byte(envApp))
	out, err := MarshalPublic(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "prodkey") || strings.Contains(string(out), "sealed") || !strings.Contains(string(out), "MODE") {
		t.Errorf("public spec:\n%s", out)
	}
}

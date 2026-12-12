package resource

import (
	"strings"
	"testing"
)

func load(t *testing.T) *Registry {
	t.Helper()
	r, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Every embedded module follows the contract, which Load checks.
func TestEmbeddedModulesFollowTheContract(t *testing.T) {
	r := load(t)
	if len(r.Modules()) < 5 {
		t.Fatalf("modules: %v", r.Modules())
	}
	for _, m := range r.Modules() {
		files, err := m.Files()
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v %v", m.ID, files, err)
		}
		if m.Kind == Bucket && !m.Outputs["secret_key"].Secret {
			t.Errorf("%s hands out a secret key that is not marked secret", m.ID)
		}
		if m.Kind == Postgres && !m.Outputs["url"].Secret {
			t.Errorf("%s: a connection url holds a password and must be secret", m.ID)
		}
	}
}

func TestResolve(t *testing.T) {
	r := load(t)
	cases := []struct {
		provider string
		kind     Kind
		module   string
		module_  string // expected module id, "" for none
		cluster  bool
		err      string
	}{
		{"aws", Postgres, "", "aws/rds-postgres", false, ""},
		{"aws", Bucket, "", "aws/s3-bucket", false, ""},
		// Hetzner has no managed Postgres, and minikloud can run one in the cluster.
		{"hetzner", Postgres, "", "", true, ""},
		{"hetzner", Redis, "", "", true, ""},
		// Nothing runs MySQL in the cluster, so the error names where one is.
		{"hetzner", MySQL, "", "", false, "hetzner has no mysql; available at aws/rds-mysql"},
		{"hetzner", Bucket, "", "", true, ""}, // RustFS
		{"hetzner", DNS, "", "", false, "hetzner has no dns"},
		// An explicit module is the escape hatch, and must match the kind.
		{"hetzner", Postgres, "aws/rds-postgres", "aws/rds-postgres", false, ""},
		{"aws", Redis, "aws/rds-postgres", "", false, "makes postgres, not redis"},
		{"aws", Redis, "aws/nope", "", false, `no module "aws/nope"`},
	}
	for _, c := range cases {
		p, err := r.Resolve(c.provider, c.kind, c.module)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s %s: error %v, want %q", c.provider, c.kind, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %s: %v", c.provider, c.kind, err)
			continue
		}
		got := ""
		if p.Module != nil {
			got = p.Module.ID
		}
		if got != c.module_ || p.InCluster != c.cluster {
			t.Errorf("%s %s: got %q in-cluster %v, want %q %v", c.provider, c.kind, got, p.InCluster, c.module_, c.cluster)
		}
	}
}

func TestMapCoversEveryKindAndProvider(t *testing.T) {
	r := load(t)
	cells := r.Map([]string{"aws", "hetzner"})
	if len(cells) != len(Kinds)*2 {
		t.Fatalf("%d cells", len(cells))
	}
	for _, c := range cells {
		if c.Provider == "hetzner" && len(c.Modules) > 0 {
			t.Errorf("hetzner has no modules yet, the map says %v", c)
		}
		if c.Kind == Postgres && c.Provider == "aws" && (len(c.Modules) != 1 || c.Tested != TestedDouble) {
			t.Errorf("aws postgres: %+v", c)
		}
	}
}

func TestAModuleBreakingTheContractIsRefused(t *testing.T) {
	m := Module{Provider: "aws", Kind: Bucket, Tested: "sure"}
	if err := m.check("aws-x"); err == nil || !strings.Contains(err.Error(), "tested") {
		t.Fatalf("%v", err)
	}
	m = Module{Provider: "aws", Kind: "queue", Tested: TestedNone}
	if err := m.check("aws-x"); err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatalf("%v", err)
	}
}

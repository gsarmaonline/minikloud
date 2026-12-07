package platform

import (
	"os/exec"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"minikloud/internal/store"
)

func stepOf(t *testing.T, p Plan, name string) Step {
	t.Helper()
	for _, s := range p.Steps {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no step %s", name)
	return Step{}
}

// The issuer exists only while the cluster has an email, and it follows the
// email and the staging switch.
func TestIssuerFollowsTLSSettings(t *testing.T) {
	off, err := Current.MakePlanFor("", nil, TLS{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepOf(t, off, "letsencrypt"); s.Enabled || s.Action != ActionAbsent {
		t.Fatalf("without an email: %+v", s.Action)
	}

	on, err := Current.MakePlanFor("", nil, TLS{Email: "ops@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := stepOf(t, on, "letsencrypt")
	if !s.Enabled || s.Action != ActionInstall {
		t.Fatalf("with an email: %s", s.Action)
	}
	var issuer struct {
		Kind string `yaml:"kind"`
		Spec struct {
			ACME struct {
				Server string `yaml:"server"`
				Email  string `yaml:"email"`
				Key    struct {
					Name string `yaml:"name"`
				} `yaml:"privateKeySecretRef"`
			} `yaml:"acme"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(s.YAML), &issuer); err != nil {
		t.Fatalf("%v\n%s", err, s.YAML)
	}
	acme := issuer.Spec.ACME
	if issuer.Kind != "ClusterIssuer" || acme.Email != "ops@example.com" ||
		acme.Server != "https://acme-v02.api.letsencrypt.org/directory" || acme.Key.Name != "letsencrypt-account" {
		t.Fatalf("production issuer: %+v", issuer)
	}

	staging, _ := Current.MakePlanFor("", nil, TLS{Email: "ops@example.com", Staging: true}, nil)
	ss := stepOf(t, staging, "letsencrypt")
	if !strings.Contains(ss.YAML, "acme-staging-v02") || !strings.Contains(ss.YAML, "letsencrypt-account-staging") || ss.Hash == s.Hash {
		t.Fatalf("staging issuer:\n%s", ss.YAML)
	}

	// Once installed, a new email is a settings change, and clearing it removes the issuer.
	installed := []store.InstalledComponent{{Component: "letsencrypt", Version: s.Version, ConfigHash: s.Hash}}
	same, _ := Current.MakePlanFor("", nil, TLS{Email: "ops@example.com"}, installed)
	if a := stepOf(t, same, "letsencrypt").Action; a != ActionNone {
		t.Fatalf("unchanged: %s", a)
	}
	other, _ := Current.MakePlanFor("", nil, TLS{Email: "other@example.com"}, installed)
	if a := stepOf(t, other, "letsencrypt").Action; a != ActionUpdate {
		t.Fatalf("new email: %s", a)
	}
	cleared, _ := Current.MakePlanFor("", nil, TLS{}, installed)
	if a := stepOf(t, cleared, "letsencrypt").Action; a != ActionRemove {
		t.Fatalf("cleared: %s", a)
	}
}

// The issuer shares cert-manager's namespace. Removing it must not delete
// that namespace, and installing it waits for the issuer to be ready.
func TestIssuerScripts(t *testing.T) {
	p, _ := Current.MakePlanFor("", nil, TLS{Email: "ops@example.com"}, nil)
	r := stepOf(t, p, "letsencrypt").Rendered
	remove := removeScript(r)
	if strings.Contains(remove, "delete namespace") || !strings.Contains(remove, "delete --ignore-not-found") {
		t.Fatalf("remove script:\n%s", remove)
	}
	apply := applyScript(r)
	if !strings.Contains(apply, "wait --for=condition=Ready clusterissuer/letsencrypt") ||
		!strings.Contains(apply, "{.status.conditions[*].message}") {
		t.Fatalf("apply script:\n%s", apply)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(apply)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("apply script does not parse: %v\n%s", err, out)
		}
	}
	cm, _ := Current.Lookup("cert-manager")
	cr, _ := Render(cm, Current.Desired(nil))
	if !strings.Contains(removeScript(cr), "delete namespace cert-manager") {
		t.Fatal("removing cert-manager itself must delete its namespace")
	}
}

// An email that is not an address, or that has YAML in it, never reaches the
// manifest as anything but a quoted string.
func TestIssuerEmailIsQuoted(t *testing.T) {
	p, _ := Current.MakePlanFor("", nil, TLS{Email: "x@example.com\"\nkind: Secret"}, nil)
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(stepOf(t, p, "letsencrypt").YAML), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["kind"] != "ClusterIssuer" {
		t.Fatalf("an email changed the kind: %v", doc["kind"])
	}
}

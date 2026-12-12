// Package resource is the map of what each cloud provider can give an app
// besides servers: buckets, managed databases, Redis, DNS records.
//
// Every offering is a Terraform module embedded in the binary, with a
// module.yaml beside it that says which provider and kind it is, what it
// takes and gives, and how far it has been tested. The map is built from those
// files, so it cannot disagree with the modules that exist. A kind a provider
// has no module for is not offered, and asking for it fails when the spec is
// saved, not when Terraform runs.
package resource

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed modules
var modules embed.FS

// Kind is a portable sort of resource an app can ask for.
type Kind string

const (
	Bucket   Kind = "bucket"
	Postgres Kind = "postgres"
	MySQL    Kind = "mysql"
	Redis    Kind = "redis"
	DNS      Kind = "dns"
)

// Known reports whether minikloud has this kind.
func (k Kind) Known() bool {
	for _, kk := range Kinds {
		if kk == k {
			return true
		}
	}
	return false
}

// InClusterKind reports whether minikloud can run the kind inside a cluster,
// so it needs no cloud account.
func (k Kind) InClusterKind() bool { return inCluster[k] }

// Kinds lists every kind minikloud knows, in the order they are shown.
var Kinds = []Kind{Postgres, MySQL, Redis, Bucket, DNS}

// Tested says how far a module has been checked.
type Tested string

const (
	TestedReal   Tested = "real"   // applied against the provider's own service
	TestedDouble Tested = "double" // applied against a stand-in such as moto
	TestedNone   Tested = "none"   // validated for shape only
)

// Variable is one input of a module.
type Variable struct {
	Type     string `yaml:"type" json:"type"`
	Required bool   `yaml:"required,omitempty" json:"required,omitempty"`
	Default  string `yaml:"default,omitempty" json:"default,omitempty"`
}

// Output is one value a module gives.
type Output struct {
	Secret bool `yaml:"secret,omitempty" json:"secret,omitempty"`
}

// Features are the things minikloud can do with a module's state.
type Features struct {
	Adopt  bool `yaml:"adopt" json:"adopt"`
	Drift  bool `yaml:"drift" json:"drift"`
	Export bool `yaml:"export" json:"export"`
}

// Module is one offering: a provider's way of making a kind.
type Module struct {
	// ID is "provider/kind-name", for instance "aws/rds-postgres".
	ID          string              `yaml:"-" json:"id"`
	Provider    string              `yaml:"provider" json:"provider"`
	Kind        Kind                `yaml:"kind" json:"kind"`
	Title       string              `yaml:"title" json:"title"`
	Variables   map[string]Variable `yaml:"variables" json:"variables"`
	Outputs     map[string]Output   `yaml:"outputs" json:"outputs"`
	Features    Features            `yaml:"features" json:"features"`
	Constraints map[string]string   `yaml:"constraints,omitempty" json:"constraints,omitempty"`
	SizeClasses map[string]string   `yaml:"size_classes,omitempty" json:"size_classes,omitempty"`
	DataBearing bool                `yaml:"data_bearing" json:"data_bearing"`
	Tested      Tested              `yaml:"tested" json:"tested"`
	Dir         string              `yaml:"-" json:"-"`
}

// Files returns the Terraform files of the module, by name.
func (m Module) Files() (map[string][]byte, error) {
	entries, err := fs.ReadDir(modules, m.Dir)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tf") {
			b, err := fs.ReadFile(modules, m.Dir+"/"+e.Name())
			if err != nil {
				return nil, err
			}
			out[e.Name()] = b
		}
	}
	return out, nil
}

// Registry is every module, found once.
type Registry struct{ mods []Module }

// Load reads the embedded modules and checks each one against the contract.
func Load() (*Registry, error) {
	entries, err := fs.ReadDir(modules, "modules")
	if err != nil {
		return nil, err
	}
	r := &Registry{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := "modules/" + e.Name()
		raw, err := fs.ReadFile(modules, dir+"/module.yaml")
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", e.Name(), err)
		}
		var m Module
		if err := yaml.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("module %s: %w", e.Name(), err)
		}
		m.Dir = dir
		// The directory is "<provider>-<name>"; the ID is "<provider>/<name>".
		m.ID = strings.Replace(e.Name(), "-", "/", 1)
		if err := m.check(e.Name()); err != nil {
			return nil, fmt.Errorf("module %s: %w", e.Name(), err)
		}
		r.mods = append(r.mods, m)
	}
	sort.Slice(r.mods, func(i, j int) bool { return r.mods[i].ID < r.mods[j].ID })
	return r, nil
}

// check holds a module to the contract.
func (m Module) check(dirName string) error {
	if !strings.HasPrefix(dirName, m.Provider+"-") {
		return fmt.Errorf("directory does not start with its provider %q", m.Provider)
	}
	known := false
	for _, k := range Kinds {
		known = known || k == m.Kind
	}
	if !known {
		return fmt.Errorf("unknown kind %q", m.Kind)
	}
	switch m.Tested {
	case TestedReal, TestedDouble, TestedNone:
	default:
		return fmt.Errorf("tested is %q, not real, double or none", m.Tested)
	}
	files, err := m.Files()
	if err != nil {
		return err
	}
	tf := ""
	for _, b := range files {
		tf += string(b)
	}
	if tf == "" {
		return fmt.Errorf("no .tf files")
	}
	// minikloud sets "name" itself, and every declared variable must exist.
	if !strings.Contains(tf, `variable "name"`) {
		return fmt.Errorf(`no variable "name"`)
	}
	for v := range m.Variables {
		if !strings.Contains(tf, `variable "`+v+`"`) {
			return fmt.Errorf("variable %q is declared in module.yaml and not in the .tf files", v)
		}
	}
	for o := range m.Outputs {
		if !strings.Contains(tf, `output "`+o+`"`) {
			return fmt.Errorf("output %q is declared in module.yaml and not in the .tf files", o)
		}
	}
	if len(m.SizeClasses) > 0 {
		for _, c := range []string{"small", "medium", "large"} {
			if m.SizeClasses[c] == "" {
				return fmt.Errorf("size_classes has no %q", c)
			}
		}
	}
	return nil
}

// Modules returns every module.
func (r *Registry) Modules() []Module { return append([]Module(nil), r.mods...) }

// Get finds a module by its ID.
func (r *Registry) Get(id string) (Module, bool) {
	for _, m := range r.mods {
		if m.ID == id {
			return m, true
		}
	}
	return Module{}, false
}

// For lists the modules that make a kind at a provider.
func (r *Registry) For(provider string, kind Kind) []Module {
	var out []Module
	for _, m := range r.mods {
		if m.Provider == provider && m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

// Providers lists the providers that have at least one module.
func (r *Registry) Providers() []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range r.mods {
		if !seen[m.Provider] {
			seen[m.Provider] = true
			out = append(out, m.Provider)
		}
	}
	sort.Strings(out)
	return out
}

// Plan is how a request for a kind at a provider is met.
type Plan struct {
	// Module is the module to run, or nil when the kind is met in the cluster.
	Module *Module `json:"module,omitempty"`
	// InCluster is true when no managed offering exists and minikloud runs the
	// kind inside the cluster itself.
	InCluster bool `json:"in_cluster,omitempty"`
}

// inCluster lists the kinds minikloud can run inside a cluster.
var inCluster = map[Kind]bool{Postgres: true, Redis: true, Bucket: true}

// Resolve says how to meet a kind at a provider. An explicit module ID wins
// and must match the kind. Otherwise the provider's only module for the kind
// is used, and a kind it has none for falls back to the cluster when
// minikloud can run it there. Anything else is an error that says what is
// available instead.
func (r *Registry) Resolve(provider string, kind Kind, module string) (Plan, error) {
	if module != "" {
		m, ok := r.Get(module)
		if !ok {
			return Plan{}, fmt.Errorf("no module %q", module)
		}
		if m.Kind != kind {
			return Plan{}, fmt.Errorf("module %s makes %s, not %s", m.ID, m.Kind, kind)
		}
		return Plan{Module: &m}, nil
	}
	switch have := r.For(provider, kind); len(have) {
	case 1:
		return Plan{Module: &have[0]}, nil
	case 0:
		if inCluster[kind] {
			return Plan{InCluster: true}, nil
		}
		return Plan{}, fmt.Errorf("%s has no %s; %s", provider, kind, r.elsewhere(kind))
	default:
		ids := make([]string, len(have))
		for i, m := range have {
			ids[i] = m.ID
		}
		return Plan{}, fmt.Errorf("%s has several modules for %s (%s); name one", provider, kind, strings.Join(ids, ", "))
	}
}

func (r *Registry) elsewhere(kind Kind) string {
	var ids []string
	for _, m := range r.mods {
		if m.Kind == kind {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return "no provider has one yet"
	}
	return "available at " + strings.Join(ids, ", ")
}

// Cell is one place of the capability map.
type Cell struct {
	Kind      Kind     `json:"kind"`
	Provider  string   `json:"provider"`
	Modules   []string `json:"modules,omitempty"`
	Tested    Tested   `json:"tested,omitempty"`
	InCluster bool     `json:"in_cluster,omitempty"`
}

// Map is the full capability map: every kind against every provider that
// minikloud makes servers at, with what is behind each cell. Absent
// cells have no modules and are not in the cluster either.
func (r *Registry) Map(providers []string) []Cell {
	var out []Cell
	for _, k := range Kinds {
		for _, p := range providers {
			c := Cell{Kind: k, Provider: p, InCluster: inCluster[k]}
			for _, m := range r.For(p, k) {
				c.Modules = append(c.Modules, m.ID)
				if c.Tested == "" || rank(m.Tested) > rank(c.Tested) {
					c.Tested = m.Tested
				}
			}
			out = append(out, c)
		}
	}
	return out
}

func rank(t Tested) int {
	switch t {
	case TestedReal:
		return 2
	case TestedDouble:
		return 1
	}
	return 0
}

// Value is an output of a module after it was applied.
type Value struct {
	Value  string
	Secret bool
}

// Applied is what applying a resource came to.
type Applied struct {
	Module  string
	Account string
	Outputs map[string]Value
}

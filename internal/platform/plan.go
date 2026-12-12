package platform

import (
	"fmt"
	"slices"

	"minikloud/internal/store"
)

// Action is what applying the bundle does to one component.
type Action string

const (
	// ActionNone: the component is installed as the bundle wants it. Apply
	// still re-applies it, which repairs changes made by hand.
	ActionNone Action = "none"
	// ActionInstall: the component is wanted and not installed.
	ActionInstall Action = "install"
	// ActionUpgrade: the bundle has another version.
	ActionUpgrade Action = "upgrade"
	// ActionUpdate: same version, different settings.
	ActionUpdate Action = "update"
	// ActionRemove: installed and no longer wanted.
	ActionRemove Action = "remove"
	// ActionAbsent: not wanted and not installed.
	ActionAbsent Action = "absent"
)

// Step is one component in a plan.
type Step struct {
	Rendered
	Enabled bool // part of the desired state
	// Installed is the recorded version; empty when not installed.
	Installed string
	Action    Action
}

// Plan is what applying a bundle to one cluster would do.
type Plan struct {
	Bundle string
	// Applied is the bundle the cluster last applied completely.
	Applied string
	Steps   []Step
	// Unknown lists recorded components the bundle no longer has. Apply
	// removes nothing it cannot render, so they are only reported.
	Unknown []string
}

// Changes counts the steps that change the cluster.
func (p Plan) Changes() int {
	n := 0
	for _, s := range p.Steps {
		if s.Action != ActionNone && s.Action != ActionAbsent {
			n++
		}
	}
	return n
}

// Desired returns the enabled set: every required component, plus the
// optional ones in addons.
func (b Bundle) Desired(addons []string) map[string]bool {
	return b.DesiredFor(addons, TLS{})
}

// TLS is the certificate setting of a cluster.
type TLS struct {
	Email   string
	Staging bool
	// Cluster is the cluster the plan is for; the portals of its components
	// are served at paths that include it.
	Cluster int64
}

// DesiredFor is Desired for a cluster with certificate settings: a component
// that depends on them is wanted only while they are set.
func (b Bundle) DesiredFor(addons []string, tls TLS) map[string]bool {
	enabled := map[string]bool{}
	for _, c := range b.Components {
		switch {
		case c.When == "acme":
			if tls.Email != "" {
				enabled[c.Name] = true
			}
		case !c.Optional || slices.Contains(addons, c.Name):
			enabled[c.Name] = true
		}
	}
	return enabled
}

// MakePlan compares a bundle with what a cluster has recorded.
func (b Bundle) MakePlan(applied string, addons []string, installed []store.InstalledComponent) (Plan, error) {
	return b.MakePlanFor(applied, addons, TLS{}, installed)
}

// MakePlanFor is MakePlan for a cluster with certificate settings.
func (b Bundle) MakePlanFor(applied string, addons []string, tls TLS, installed []store.InstalledComponent) (Plan, error) {
	enabled := b.DesiredFor(addons, tls)
	settings := Settings{enabled: enabled, ClusterID: tls.Cluster, ACMEEmail: tls.Email, ACMEStaging: tls.Staging}
	have := map[string]store.InstalledComponent{}
	for _, ic := range installed {
		have[ic.Component] = ic
	}
	p := Plan{Bundle: b.Version, Applied: applied}
	for _, c := range b.Components {
		r, err := RenderWith(c, settings)
		if err != nil {
			return Plan{}, err
		}
		s := Step{Rendered: r, Enabled: enabled[c.Name]}
		ic, ok := have[c.Name]
		if ok {
			s.Installed = ic.Version
		}
		switch {
		case s.Enabled && !ok:
			s.Action = ActionInstall
		case s.Enabled && ic.Version != c.Version:
			s.Action = ActionUpgrade
		case s.Enabled && ic.ConfigHash != r.Hash:
			s.Action = ActionUpdate
		case s.Enabled:
			s.Action = ActionNone
		case ok:
			s.Action = ActionRemove
		default:
			s.Action = ActionAbsent
		}
		p.Steps = append(p.Steps, s)
		delete(have, c.Name)
	}
	for name := range have {
		p.Unknown = append(p.Unknown, name)
	}
	slices.Sort(p.Unknown)
	return p, nil
}

// order returns the steps in the order apply runs them: removals first, in
// reverse bundle order, then every enabled component in bundle order.
func (p Plan) order() []Step {
	var out []Step
	for i := len(p.Steps) - 1; i >= 0; i-- {
		if p.Steps[i].Action == ActionRemove {
			out = append(out, p.Steps[i])
		}
	}
	for _, s := range p.Steps {
		if s.Enabled {
			out = append(out, s)
		}
	}
	return out
}

func (s Step) verb() string {
	switch s.Action {
	case ActionInstall:
		return "Installing"
	case ActionUpgrade:
		return fmt.Sprintf("Upgrading (%s -> %s)", s.Installed, s.Version)
	case ActionUpdate:
		return "Updating the settings of"
	case ActionRemove:
		return "Removing"
	default:
		return "Checking"
	}
}

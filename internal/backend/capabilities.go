package backend

import "minikloud/internal/store"

// Capabilities are what minikloud can do for a cluster of a kind. A feature
// that needs one is refused with a reason when it is missing, instead of
// failing halfway on a cluster that is not shaped for it.
type Capabilities struct {
	// Nodes: minikloud holds the machines, so it can install and remove k3s.
	Nodes bool `json:"nodes"`
	// Platform: minikloud installs and upgrades the platform bundle
	// (cert-manager, the registry, BuildKit, the optional add-ons).
	Platform bool `json:"platform"`
	// Builds: apps can build images from Git, which needs the platform's
	// registry and BuildKit.
	Builds bool `json:"builds"`
}

// CapabilitiesOf returns the capabilities of a cluster kind.
func CapabilitiesOf(kind string) Capabilities {
	if kind == store.KindKubeconfig {
		return Capabilities{}
	}
	return Capabilities{Nodes: true, Platform: true, Builds: true}
}

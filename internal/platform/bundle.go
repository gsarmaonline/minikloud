// Package platform installs and upgrades the software minikloud runs on
// every cluster: Argo CD, cert-manager, the registry, BuildKit and so on.
//
// The software comes as a versioned bundle. A bundle pins every component to
// one version with one configuration, so all clusters on the same bundle run
// the same thing. Applying a bundle to a cluster computes a plan against what
// the cluster last recorded (install, upgrade, update, remove), applies the
// components in order, and waits until each one is healthy before the next
// starts. A component is recorded only once it is healthy, so a failed apply
// can simply be run again.
//
// Helm charts are installed through the k3s Helm controller (HelmChart
// resources in kube-system), which needs no Git or OCI repository. Software
// without a chart is applied from manifests embedded in this package.
package platform

import (
	"embed"
	"fmt"
)

//go:embed manifests/*.yaml
var manifestFS embed.FS

// Bundle is one version of the platform.
type Bundle struct {
	// Version changes whenever a component, a version or a setting changes.
	Version    string
	Components []Component
}

// Component is one piece of platform software.
type Component struct {
	Name        string
	Title       string
	Description string
	// Optional components are installed only when turned on for a cluster.
	Optional bool
	// Namespace holds everything the component runs. Removing the component
	// deletes the namespace.
	Namespace string
	// Version is the version shown and recorded: the chart version, or the
	// release of a manifest.
	Version string

	// Exactly one of Helm and Manifest is set.
	Helm     *Helm
	Manifest string // file name under manifests/
	// Template makes the manifest a text/template that runs with Settings.
	Template bool

	// When makes a required component depend on a setting of the cluster:
	// "acme" means the cluster has a Let's Encrypt email.
	When string
	// KeepNamespace leaves the namespace alone when the component is
	// removed, because it is shared with another component.
	KeepNamespace bool
	// WaitFor is a kubectl resource, such as clusterissuer/letsencrypt, that
	// must be Ready before the component counts as healthy.
	WaitFor string

	// Portal is the web UI of the component, if it has one. minikloud
	// proxies it, signed in, at /portal/<cluster>/<component>/.
	Portal *Portal
}

// Portal says how to reach a component's web UI inside the cluster.
type Portal struct {
	// Service and Port are the Kubernetes Service that serves the UI, in
	// the component's namespace.
	Service string
	Port    int
	// Login is how minikloud signs the admin in: "argocd" logs in with the
	// initial admin password; "grafana" sends the user in a header that
	// Grafana trusts. Empty means the UI needs no login.
	Login string
	// Landing is the page the link opens, under the portal path.
	Landing string
	// StripPrefix removes the portal path before the request reaches the
	// tool, for one that is told its sub-path but serves from its root, as
	// Forgejo does.
	StripPrefix bool
}

// Helm is a chart from a Helm repository, or an OCI registry when Chart is an
// oci:// address and Repo is empty.
type Helm struct {
	Repo  string
	Chart string
	// Values is a text/template for the chart values. It runs with a
	// Settings, so a component can depend on which add-ons are on.
	Values string
}

// Settings is what a values template can see.
type Settings struct {
	enabled map[string]bool
	// ClusterID is the cluster the values are for. Portals are served at a
	// path that includes it, and the UI is told that path.
	ClusterID int64
	// ACMEEmail is the Let's Encrypt contact of the cluster; ACMEStaging
	// selects the staging service.
	ACMEEmail   string
	ACMEStaging bool
}

// PortalPath is where minikloud serves the UI of a component of this
// cluster. The component is configured to expect it, so the proxy can pass
// paths through unchanged.
func (s Settings) PortalPath(component string) string {
	return fmt.Sprintf("/portal/%d/%s", s.ClusterID, component)
}

// On reports whether a component is part of the cluster's desired state.
func (s Settings) On(name string) bool { return s.enabled[name] }

// Lookup returns a component by name.
func (b Bundle) Lookup(name string) (Component, bool) {
	for _, c := range b.Components {
		if c.Name == name {
			return c, true
		}
	}
	return Component{}, false
}

// Current is the bundle minikloud applies.
var Current = Bundle{
	Version: "2026.12.5",
	Components: []Component{
		{
			Name:        "cert-manager",
			Title:       "cert-manager",
			Description: "Issues and renews TLS certificates.",
			Namespace:   "cert-manager",
			Version:     "v1.21.3",
			Helm: &Helm{
				Repo:  "https://charts.jetstack.io",
				Chart: "cert-manager",
				Values: `crds:
  enabled: true
`,
			},
		},
		{
			Name:        "argo-cd",
			Title:       "Argo CD",
			Description: "Deploys apps from Git and keeps them in sync.",
			Namespace:   "argocd",
			Version:     "10.20.4",
			Portal:      &Portal{Service: "argocd-server", Port: 80, Login: "argocd"},
			Helm: &Helm{
				Repo:  "https://argoproj.github.io/argo-helm",
				Chart: "argo-cd",
				// The UI is reached through minikloud, which terminates TLS,
				// and logins are local, so Dex is not needed.
				Values: `fullnameOverride: argocd
configs:
  params:
    server.insecure: true
    server.rootpath: {{.PortalPath "argo-cd"}}
    server.basehref: {{.PortalPath "argo-cd"}}
dex:
  enabled: false
`,
			},
		},
		{
			Name:          "letsencrypt",
			Title:         "Let's Encrypt issuer",
			Description:   "Issues free TLS certificates for app domains. Installed when a contact email is set.",
			When:          "acme",
			Namespace:     "cert-manager",
			KeepNamespace: true,
			Version:       "1",
			Manifest:      "letsencrypt.yaml",
			Template:      true,
			WaitFor:       "clusterissuer/letsencrypt",
		},
		{
			Name:        "system-upgrade-controller",
			Title:       "System upgrade controller",
			Description: "Upgrades k3s on the nodes, one node at a time.",
			Namespace:   "system-upgrade",
			Version:     "v0.21.1",
			Manifest:    "system-upgrade-controller.yaml",
		},
		{
			Name:        "zot",
			Title:       "Registry (zot)",
			Description: "Stores the images minikloud builds for this cluster.",
			Namespace:   "minikloud-registry",
			Version:     "0.1.139",
			Helm: &Helm{
				Repo:  "https://zotregistry.dev/helm-charts",
				Chart: "zot",
				// ClusterIP only: the registry has no authentication yet, so it
				// must not listen on a node port.
				Values: `service:
  type: ClusterIP
persistence: true
pvc:
  create: true
  storage: 20Gi
`,
			},
		},
		{
			Name:          "registry-proxy",
			Title:         "Registry proxy",
			Description:   "Lets the nodes pull the images minikloud builds, as localhost:5000.",
			Namespace:     "minikloud-registry",
			KeepNamespace: true,
			Version:       "1",
			Manifest:      "registry-proxy.yaml",
		},
		{
			Name:        "buildkit",
			Title:       "BuildKit",
			Description: "Builds app images inside the cluster.",
			Namespace:   "minikloud-build",
			Version:     "v0.35.1",
			Manifest:    "buildkit.yaml",
		},
		{
			Name:        "victoria-metrics",
			Title:       "VictoriaMetrics",
			Description: "Collects and stores metrics from the cluster.",
			Optional:    true,
			Namespace:   "victoria-metrics",
			Version:     "0.52.0",
			Helm: &Helm{
				Repo:  "https://victoriametrics.github.io/helm-charts",
				Chart: "victoria-metrics-single",
				Values: `server:
  fullnameOverride: victoria-metrics
  retentionPeriod: 30d
  persistentVolume:
    enabled: true
    size: 20Gi
  scrape:
    enabled: true
`,
			},
		},
		{
			Name:        "victoria-logs",
			Title:       "VictoriaLogs",
			Description: "Collects and stores the logs of every pod.",
			Optional:    true,
			Namespace:   "victoria-logs",
			Version:     "0.13.14",
			Helm: &Helm{
				Repo:  "https://victoriametrics.github.io/helm-charts",
				Chart: "victoria-logs-single",
				// The chart's Vector agent ships every pod's logs to it.
				Values: `server:
  fullnameOverride: victoria-logs
  retentionPeriod: 14d
  persistentVolume:
    enabled: true
    size: 20Gi
vector:
  enabled: true
`,
			},
		},
		{
			Name:        "openbao",
			Title:       "OpenBao",
			Description: "A secret manager that apps can read secrets from. minikloud sets it up and unseals it.",
			Optional:    true,
			Namespace:   "openbao",
			Version:     "0.30.8",
			Helm: &Helm{
				Repo:  "https://openbao.github.io/openbao-helm",
				Chart: "openbao",
				// One server with its own volume. A sealed or new server still
				// counts as ready, so the install finishes and minikloud can
				// initialise and unseal it.
				Values: `fullnameOverride: openbao
injector:
  enabled: false
ui:
  enabled: true
server:
  # The chart's default, OnDelete, cannot be waited for.
  updateStrategyType: RollingUpdate
  readinessProbe:
    enabled: true
    path: "/v1/sys/health?standbyok=true&sealedcode=204&uninitcode=204"
  standalone:
    enabled: true
  dataStorage:
    enabled: true
    size: 1Gi
`,
			},
		},
		{
			Name:        "forgejo",
			Title:       "Forgejo",
			Description: "Hosts Git repositories in the cluster, with a web UI. Git sync can use one as its repository.",
			Optional:    true,
			Namespace:   "forgejo",
			Version:     "17.3.4",
			Portal:      &Portal{Service: "forgejo-http", Port: 3000, Login: "forgejo", Landing: "", StripPrefix: true},
			Helm: &Helm{
				Chart: "oci://code.forgejo.org/forgejo-helm/forgejo",
				// One pod with SQLite and its repositories on a volume. Only
				// minikloud reaches the web UI, through its portal, which
				// sends the admin's name in a header that Forgejo trusts, so
				// there is no login page and nobody registers. The admin
				// password is made by the chart and kept in its secret.
				Values: `fullnameOverride: forgejo
persistence:
  enabled: true
  size: 10Gi
gitea:
  admin:
    username: minikloud
    email: minikloud@forgejo.local
    passwordMode: initialOnlyNoReset
  config:
    server:
      ROOT_URL: "http://forgejo-http.forgejo.svc:3000{{.PortalPath "forgejo"}}/"
      DOMAIN: forgejo-http.forgejo.svc
      OFFLINE_MODE: true
    service:
      DISABLE_REGISTRATION: true
      ENABLE_REVERSE_PROXY_AUTHENTICATION: true
      ENABLE_REVERSE_PROXY_AUTO_REGISTRATION: false
      REQUIRE_SIGNIN_VIEW: true
    security:
      REVERSE_PROXY_TRUSTED_PROXIES: "*"
      REVERSE_PROXY_AUTHENTICATION_USER: X-WEBAUTH-USER
    repository:
      DEFAULT_BRANCH: main
`,
			},
		},
		{
			Name:        "grafana",
			Title:       "Grafana",
			Description: "Dashboards for metrics and logs.",
			Optional:    true,
			Namespace:   "grafana",
			Version:     "14.7.1",
			Portal:      &Portal{Service: "grafana", Port: 80, Login: "grafana", Landing: ""},
			Helm: &Helm{
				Repo:  "https://grafana-community.github.io/helm-charts",
				Chart: "grafana",
				// Data sources follow the add-ons that are on, so turning
				// VictoriaMetrics or VictoriaLogs on or off updates Grafana.
				// Only minikloud reaches Grafana, through its portal, which
				// sends the user name in a header: Grafana trusts it and signs
				// that user in as an admin, so there is no login page.
				Values: `persistence:
  enabled: true
  size: 2Gi
grafana.ini:
  server:
    root_url: "%(protocol)s://%(domain)s{{.PortalPath "grafana"}}/"
    serve_from_sub_path: true
  auth.proxy:
    enabled: true
    header_name: X-WEBAUTH-USER
    header_property: username
    auto_sign_up: true
  users:
    auto_assign_org_role: Admin
{{- if .On "victoria-logs"}}
plugins:
  - victoriametrics-logs-datasource
{{- end}}
datasources:
  datasources.yaml:
    apiVersion: 1
    datasources:
{{- if .On "victoria-metrics"}}
      - name: VictoriaMetrics
        type: prometheus
        url: http://victoria-metrics.victoria-metrics.svc:8428
        access: proxy
        isDefault: true
{{- end}}
{{- if .On "victoria-logs"}}
      - name: VictoriaLogs
        type: victoriametrics-logs-datasource
        url: http://victoria-logs.victoria-logs.svc:9428
        access: proxy
{{- end}}
{{- if not (or (.On "victoria-metrics") (.On "victoria-logs"))}} []{{end}}
`,
			},
		},
	},
}

// validate checks a bundle's own consistency. It runs in tests.
func (b Bundle) validate() error {
	seen := map[string]bool{}
	for _, c := range b.Components {
		if seen[c.Name] {
			return fmt.Errorf("component %s is listed twice", c.Name)
		}
		seen[c.Name] = true
		if (c.Helm == nil) == (c.Manifest == "") {
			return fmt.Errorf("component %s needs exactly one of a chart and a manifest", c.Name)
		}
		if c.Namespace == "" || c.Version == "" {
			return fmt.Errorf("component %s needs a namespace and a version", c.Name)
		}
	}
	return nil
}

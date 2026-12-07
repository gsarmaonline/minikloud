package platform

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"text/template"
)

// Rendered is a component as it is applied to one cluster.
type Rendered struct {
	Component
	// YAML is the manifest sent to the cluster.
	YAML string
	// Hash identifies the manifest, so a changed setting shows in the plan.
	Hash string
}

// managedBy labels every object minikloud applies.
const managedBy = "app.kubernetes.io/managed-by: minikloud"

var helmChartTemplate = template.Must(template.New("helmchart").Parse(`apiVersion: helm.cattle.io/v1
kind: HelmChart
metadata:
  name: {{.Name}}
  namespace: kube-system
  labels:
    ` + managedBy + `
spec:
  repo: {{.Repo}}
  chart: {{.Chart}}
  version: "{{.Version}}"
  targetNamespace: {{.Namespace}}
  createNamespace: true
  valuesContent: |-
{{.Values}}
`))

// Render produces the manifest of a component for a cluster whose desired
// components are enabled.
func Render(c Component, enabled map[string]bool) (Rendered, error) {
	return RenderWith(c, Settings{enabled: enabled})
}

// RenderWith is Render for a cluster with its own settings.
func RenderWith(c Component, st Settings) (Rendered, error) {
	enabled := st.enabled
	var out string
	switch {
	case c.Helm != nil:
		values, err := renderValues(c, enabled)
		if err != nil {
			return Rendered{}, err
		}
		var b bytes.Buffer
		err = helmChartTemplate.Execute(&b, map[string]string{
			"Name":      c.Name,
			"Repo":      c.Helm.Repo,
			"Chart":     c.Helm.Chart,
			"Version":   c.Version,
			"Namespace": c.Namespace,
			"Values":    indent(values, "    "),
		})
		if err != nil {
			return Rendered{}, err
		}
		out = b.String()
	default:
		data, err := manifestFS.ReadFile("manifests/" + c.Manifest)
		if err != nil {
			return Rendered{}, fmt.Errorf("component %s: %w", c.Name, err)
		}
		out = string(data)
		if c.Template {
			t, err := template.New(c.Name).Option("missingkey=error").Parse(out)
			if err != nil {
				return Rendered{}, fmt.Errorf("component %s manifest: %w", c.Name, err)
			}
			var b bytes.Buffer
			if err := t.Execute(&b, st); err != nil {
				return Rendered{}, fmt.Errorf("component %s manifest: %w", c.Name, err)
			}
			out = b.String()
		}
	}
	sum := sha256.Sum256([]byte(out))
	return Rendered{Component: c, YAML: out, Hash: hex.EncodeToString(sum[:])}, nil
}

func renderValues(c Component, enabled map[string]bool) (string, error) {
	t, err := template.New(c.Name).Option("missingkey=error").Parse(c.Helm.Values)
	if err != nil {
		return "", fmt.Errorf("component %s values: %w", c.Name, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, Settings{enabled: enabled}); err != nil {
		return "", fmt.Errorf("component %s values: %w", c.Name, err)
	}
	return b.String(), nil
}

func indent(text, prefix string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = prefix + l
		}
	}
	return strings.Join(lines, "\n")
}

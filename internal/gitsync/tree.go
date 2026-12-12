package gitsync

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"minikloud/internal/spec"
)

// The repository holds one directory per cluster:
//
//	clusters/<cluster>/cluster.yaml        add-ons and TLS of the cluster
//	clusters/<cluster>/apps/<app>.yaml     an app, as the public form of its spec
//
// Anything else in the repository is left alone.

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

const header = "# Managed by minikloud git sync.\n"

// clusterFile is cluster.yaml: what can be set on a cluster without
// credentials. Creating a cluster needs those, so it is not done from here.
type clusterFile struct {
	// Addons are the optional platform components turned on.
	Addons []string `yaml:"addons,omitempty"`
	TLS    *tlsFile `yaml:"tls,omitempty"`
	// Issuer is the ClusterIssuer of a cluster minikloud did not install.
	Issuer string `yaml:"issuer,omitempty"`
}

type tlsFile struct {
	Email   string `yaml:"email,omitempty"`
	Staging bool   `yaml:"staging,omitempty"`
}

func (c clusterFile) normalized() clusterFile {
	c.Addons = append([]string(nil), c.Addons...)
	sort.Strings(c.Addons)
	if len(c.Addons) == 0 {
		c.Addons = nil
	}
	if c.TLS != nil && c.TLS.Email == "" {
		c.TLS = nil
	}
	return c
}

func (c clusterFile) marshal() ([]byte, error) {
	b, err := yaml.Marshal(c.normalized())
	if err != nil {
		return nil, err
	}
	return append([]byte(header), b...), nil
}

func clusterPath(cluster string) string { return path.Join("clusters", cluster, "cluster.yaml") }
func appPath(cluster, app string) string {
	return path.Join("clusters", cluster, "apps", app+".yaml")
}

// snapshot renders what minikloud holds as repository files. skipped lists
// what has no place in the repository, with the reason.
func (s *Service) snapshot(ctx context.Context) (files map[string][]byte, skipped []string, err error) {
	files = map[string][]byte{}
	clusters, err := s.st.ListClusters(ctx)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]string{}
	for _, c := range clusters {
		if !nameRe.MatchString(c.Name) {
			skipped = append(skipped, fmt.Sprintf("cluster %q: its name cannot be a directory name", c.Name))
			continue
		}
		byID[c.ID] = c.Name
		addons, err := s.st.ClusterAddons(ctx, c.ID)
		if err != nil {
			return nil, nil, err
		}
		cf := clusterFile{Addons: addons, Issuer: c.Issuer}
		if c.ACMEEmail != "" {
			cf.TLS = &tlsFile{Email: c.ACMEEmail, Staging: c.ACMEStaging}
		}
		b, err := cf.marshal()
		if err != nil {
			return nil, nil, err
		}
		files[clusterPath(c.Name)] = b
	}
	apps, err := s.st.ListApps(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range apps {
		cluster, ok := byID[a.ClusterID]
		switch {
		case !ok:
			skipped = append(skipped, fmt.Sprintf("app %q: its cluster has no directory", a.Name))
			continue
		case a.Environment != "":
			skipped = append(skipped, fmt.Sprintf("app %q: it is a deployment in the %s environment", a.Name, a.Environment))
			continue
		case !nameRe.MatchString(a.Name):
			skipped = append(skipped, fmt.Sprintf("app %q: its name cannot be a file name", a.Name))
			continue
		}
		raw, err := s.de.RawSpec(a)
		if err != nil {
			return nil, nil, err
		}
		b, err := spec.MarshalPublic(raw)
		if err != nil {
			return nil, nil, err
		}
		files[appPath(cluster, a.Name)] = append([]byte(header), b...)
	}
	return files, skipped, nil
}

// writeTree replaces the clusters directory of a working tree with files.
func writeTree(dir string, files map[string][]byte) error {
	if err := os.RemoveAll(filepath.Join(dir, "clusters")); err != nil {
		return err
	}
	for p, data := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			return err
		}
	}
	readme := filepath.Join(dir, "README.md")
	if _, err := os.Stat(readme); err != nil {
		return os.WriteFile(readme, []byte(readmeText), 0o644)
	}
	return nil
}

const readmeText = `# minikloud configuration

This repository mirrors a minikloud installation.

- clusters/<cluster>/cluster.yaml: add-ons and TLS of a cluster.
- clusters/<cluster>/apps/<app>.yaml: an app. Secret values are not stored here: use secret://
  references, or set the values in minikloud.

In export mode minikloud writes this repository and overwrites changes made here. In sync mode
minikloud applies what is committed here, and changes made in minikloud to these apps are refused.
`

// A desired cluster directory and what was read from it.
type dirCluster struct {
	name    string
	file    *clusterFile // nil when cluster.yaml is absent
	filePth string
	err     string
	apps    []dirApp
}

type dirApp struct {
	name string
	path string
	spec spec.Spec
	err  string
}

// readTree reads the clusters directory of a working tree. A file that does
// not parse is returned with its error, so one bad file does not hide the rest.
func readTree(dir string) ([]dirCluster, error) {
	root := filepath.Join(dir, "clusters")
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []dirCluster
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		c := dirCluster{name: e.Name(), filePth: clusterPath(e.Name())}
		if !nameRe.MatchString(c.name) {
			c.err = "the directory name is not a cluster name"
			out = append(out, c)
			continue
		}
		if b, err := os.ReadFile(filepath.Join(root, c.name, "cluster.yaml")); err == nil {
			var cf clusterFile
			dec := yaml.NewDecoder(bytes.NewReader(b))
			dec.KnownFields(true)
			if err := dec.Decode(&cf); err != nil && err.Error() != "EOF" {
				c.err = err.Error()
			} else {
				c.file = &cf
			}
		}
		appDir := filepath.Join(root, c.name, "apps")
		files, err := os.ReadDir(appDir)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		for _, f := range files {
			ext := filepath.Ext(f.Name())
			if f.IsDir() || (ext != ".yaml" && ext != ".yml") {
				continue
			}
			a := dirApp{name: strings.TrimSuffix(f.Name(), ext), path: appPath(c.name, strings.TrimSuffix(f.Name(), ext))}
			a.path = path.Join("clusters", c.name, "apps", f.Name())
			b, err := os.ReadFile(filepath.Join(appDir, f.Name()))
			if err != nil {
				return nil, err
			}
			sp, err := spec.Parse(b)
			switch {
			case err != nil:
				a.err = err.Error()
			case !nameRe.MatchString(a.name):
				a.err = "the file name is not an app name"
			case sp.Name != a.name:
				a.err = fmt.Sprintf("the file is named %s but the app is %q", f.Name(), sp.Name)
			default:
				a.spec = sp
			}
			c.apps = append(c.apps, a)
		}
		out = append(out, c)
	}
	return out, nil
}

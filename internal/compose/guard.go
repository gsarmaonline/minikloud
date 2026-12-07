package compose

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"
)

// uploadGuard is a compose-go resource loader that refuses any file outside
// the upload directory. compose-go tries resource loaders in order and its
// own local loader last, so this one sees every extends file first.
//
// A relative path cannot be checked against the directory of the file that
// declares it, so any relative path that starts with .. is refused. That is
// stricter than needed for a file in a subdirectory, and never too lenient.
type uploadGuard struct {
	dir string
}

func (g uploadGuard) Accept(path string) bool {
	return !g.inside(path)
}

func (g uploadGuard) Load(_ context.Context, path string) (string, error) {
	return "", fmt.Errorf("file %s is outside the upload", path)
}

func (g uploadGuard) Dir(path string) string {
	return filepath.Dir(path)
}

func (g uploadGuard) inside(path string) bool {
	return within(g.dir, path)
}

// within reports whether path is dir or below it. A relative path is taken
// as relative to dir.
func within(dir, path string) bool {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	rel, err := filepath.Rel(dir, filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// usesInclude reports whether an uploaded compose file has a top-level
// include. Included projects can point at env files and project directories
// anywhere on the host, so include is not loaded.
func usesInclude(files []File) bool {
	for _, f := range files {
		var doc map[string]any
		if err := yaml.NewDecoder(bytes.NewReader(f.Content)).Decode(&doc); err != nil {
			continue
		}
		if _, ok := doc["include"]; ok {
			return true
		}
	}
	return false
}

// guardEnvFiles drops every env file outside the upload before compose-go
// reads it, and returns a blocker for each one.
func guardEnvFiles(project *types.Project, dir string) []Finding {
	var findings []Finding
	for _, name := range sortedKeys(project.Services) {
		svc := project.Services[name]
		var kept []types.EnvFile
		for _, file := range svc.EnvFiles {
			if within(dir, file.Path) {
				kept = append(kept, file)
				continue
			}
			findings = append(findings, Finding{
				Service:     dnsName(name),
				Field:       "env_file",
				Disposition: Unsupported,
				Blocker:     true,
				Summary:     fmt.Sprintf("Env file %s is outside the upload and is not read.", file.Path),
				Reason:      "Only files in the upload can be used. Upload the file next to the compose file.",
			})
		}
		svc.EnvFiles = kept
		project.Services[name] = svc
	}
	return findings
}

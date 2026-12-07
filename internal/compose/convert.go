// Package compose converts a Docker Compose project into a spec.
//
// Conversion uses the official compose-go parser, so extends, profiles, env
// files and variable substitution behave as they do in Compose. Every field
// the converter understands produces a finding: mapped, changed, needs input,
// or unsupported. Fields it refuses (a privileged process, host networking, a
// device) are blockers. A result with a blocker or a missing input is not
// deployable; the spec still describes everything that did convert.
package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/template"
	"github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"

	"minikloud/internal/spec"
)

// File is one uploaded file. Name is relative to the project directory.
type File struct {
	Name    string
	Content []byte
}

// Input is a compose project plus the files it references.
type Input struct {
	// Name overrides the compose project name when set.
	Name  string
	Files []File
	// Env overrides variables from an uploaded .env file. It is not the
	// process environment: only what the caller passes is visible.
	Env map[string]string
	// Extra holds env files, extended files and bind-mounted config.
	Extra map[string][]byte
}

// Convert parses a compose project and returns the spec and the review.
func Convert(ctx context.Context, in Input) (Result, error) {
	if len(in.Files) == 0 {
		return Result{}, errors.New("no compose file")
	}
	dir, err := os.MkdirTemp("", "minikloud-compose-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)

	if err := materialize(dir, in); err != nil {
		return Result{}, err
	}
	env, dotEnv, err := projectEnv(dir, in)
	if err != nil {
		return Result{}, err
	}

	configFiles := make([]types.ConfigFile, len(in.Files))
	for i, f := range in.Files {
		path, err := safeJoin(dir, f.Name)
		if err != nil {
			return Result{}, err
		}
		configFiles[i] = types.ConfigFile{Filename: path, Content: f.Content}
	}

	declared := declaredName(in.Files)
	loaderName, explicit := "app", true
	if in.Name != "" {
		loaderName = loader.NormalizeProjectName(in.Name)
		if loaderName == "" {
			return Result{}, fmt.Errorf("app name %q is empty after normalization", in.Name)
		}
	} else if declared {
		explicit = false
	}

	var guarded []Finding
	project, err := loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir:  dir,
		ConfigFiles: configFiles,
		Environment: env,
	}, func(o *loader.Options) {
		if explicit {
			o.SetProjectName(loaderName, true)
		}
		o.Profiles = []string{"*"}
		// Nothing outside the upload may be read: extends goes through the
		// guard, include is refused, env files are checked before they are
		// read, and label files are never read.
		o.ResourceLoaders = []loader.ResourceLoader{uploadGuard{dir: dir}}
		o.SkipInclude = true
		o.SkipResolveEnvironment = true
		o.SkipResolveLabels = true
	})
	if err == nil {
		guarded = guardEnvFiles(project, dir)
		project, err = project.WithServicesEnvironmentResolved(false)
	}
	if err != nil {
		if findings, ok := inputFindings(err); ok {
			return Result{Findings: sortFindings(findings)}, nil
		}
		return Result{}, err
	}

	result := convertProject(project, dir, dotEnv)
	result.Findings = append(result.Findings, guarded...)
	if usesInclude(in.Files) {
		result.Findings = append(result.Findings, Finding{
			Field:       "include",
			Disposition: Unsupported,
			Blocker:     true,
			Summary:     "include is not supported.",
			Reason:      "Upload one merged file instead. docker compose config prints it.",
		})
	}
	if in.Name == "" && !declared {
		result.Spec.Name = ""
		result.Findings = append(result.Findings, Finding{
			Field:       "name",
			Disposition: NeedsInput,
			Summary:     "The compose file has no name.",
			Reason:      "Choose a name for the app.",
		})
	} else if got := dnsName(project.Name); got != project.Name {
		result.Spec.Name = got
		result.Findings = append(result.Findings, Finding{
			Field:       "name",
			Disposition: Changed,
			Summary:     fmt.Sprintf("The app is named %s.", got),
			Reason:      fmt.Sprintf("Compose name %s is not a DNS label.", project.Name),
		})
	}
	if in.Name != "" {
		want := dnsName(in.Name)
		if want != result.Spec.Name {
			result.Spec.Name = want
			result.Findings = append(result.Findings, Finding{
				Field:       "name",
				Disposition: Changed,
				Summary:     fmt.Sprintf("The app is named %s.", want),
				Reason:      fmt.Sprintf("Name %s is not a DNS label.", in.Name),
			})
		}
	}
	result.Findings = sortFindings(result.Findings)
	return result, nil
}

func declaredName(files []File) bool {
	for _, f := range files {
		dec := yaml.NewDecoder(bytes.NewReader(f.Content))
		var doc struct {
			Name string `yaml:"name"`
		}
		if err := dec.Decode(&doc); err == nil && doc.Name != "" {
			return true
		}
	}
	return false
}

func projectEnv(dir string, in Input) (map[string]string, bool, error) {
	env := map[string]string{}
	dotEnv := false
	path := filepath.Join(dir, ".env")
	if content, err := os.ReadFile(path); err == nil {
		parsed, err := dotenv.Parse(bytes.NewReader(content))
		if err != nil {
			return nil, false, fmt.Errorf("parse .env: %w", err)
		}
		for k, v := range parsed {
			env[k] = v
		}
		dotEnv = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	for k, v := range in.Env {
		env[k] = v
	}
	return env, dotEnv, nil
}

func materialize(dir string, in Input) error {
	files := append([]File{}, in.Files...)
	for name, content := range in.Extra {
		files = append(files, File{Name: name, Content: content})
	}
	for _, f := range files {
		if f.Name == "" {
			return errors.New("uploaded file has no name")
		}
		path, err := safeJoin(dir, f.Name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, f.Content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func safeJoin(root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || filepath.IsAbs(clean) {
		return "", fmt.Errorf("path %q escapes the upload", name)
	}
	return filepath.Join(root, clean), nil
}

func inputFindings(err error) ([]Finding, bool) {
	missing := unique(missingVars(err))
	if len(missing) > 0 && onlyMissing(err) {
		findings := make([]Finding, len(missing))
		for i, name := range missing {
			findings[i] = Finding{
				Field:       "environment",
				Disposition: NeedsInput,
				Summary:     fmt.Sprintf("Variable %s is not set.", name),
				Reason:      "Add it to the uploaded .env file or to the import environment.",
			}
		}
		return findings, true
	}
	msg := err.Error()
	if strings.Contains(msg, "env file") && strings.Contains(msg, "not found") {
		return []Finding{{
			Field:       "env_file",
			Disposition: NeedsInput,
			Summary:     "An env file from the compose project was not uploaded.",
			Reason:      msg,
		}}, true
	}
	return nil, false
}

func missingVars(err error) []string {
	if err == nil {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var out []string
		for _, part := range joined.Unwrap() {
			out = append(out, missingVars(part)...)
		}
		return out
	}
	var missing *template.MissingRequiredError
	if errors.As(err, &missing) {
		return []string{missing.Variable}
	}
	if inner := errors.Unwrap(err); inner != nil {
		return missingVars(inner)
	}
	return nil
}

// onlyMissing reports whether every error in the tree is an unset variable.
func onlyMissing(err error) bool {
	if err == nil {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		if len(joined.Unwrap()) == 0 {
			return false
		}
		for _, part := range joined.Unwrap() {
			if !onlyMissing(part) {
				return false
			}
		}
		return true
	}
	var missing *template.MissingRequiredError
	if errors.As(err, &missing) {
		return true
	}
	if inner := errors.Unwrap(err); inner != nil && inner != err {
		return onlyMissing(inner)
	}
	return false
}

func unique(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	return slices.Compact(values)
}

type workload struct {
	name    string
	service types.ServiceConfig
	job     *types.JobConfig
}

func convertProject(project *types.Project, dir string, dotEnv bool) Result {
	result := Result{Spec: spec.Spec{Name: dnsName(project.Name)}}
	if dotEnv {
		result.Findings = append(result.Findings, Finding{
			Field:       "env_file",
			Disposition: Mapped,
			Summary:     "Variables from .env are used.",
		})
	}

	var items []workload
	for _, name := range project.ServiceNames() {
		svc := project.Services[name]
		svc.Name = name
		items = append(items, workload{name: name, service: svc})
	}
	for _, name := range sortedKeys(project.Jobs) {
		job := project.Jobs[name]
		job.Name = name
		items = append(items, workload{
			name: name,
			job:  &job,
			service: types.ServiceConfig{
				Name:          name,
				Profiles:      job.Profiles,
				ContainerSpec: job.ContainerSpec,
				WorkloadSpec:  job.WorkloadSpec,
			},
		})
	}

	canon := map[string]string{}
	engines := map[string]spec.Engine{}
	for _, it := range items {
		name := dnsName(it.name)
		if prev, ok := canonOf(canon, name); ok {
			result.Findings = append(result.Findings, Finding{
				Service:     name,
				Field:       "name",
				Disposition: Unsupported,
				Blocker:     true,
				Summary:     fmt.Sprintf("%s and %s would both be named %s.", prev, it.name, name),
				Reason:      "Service names have to be distinct DNS labels.",
			})
			continue
		}
		canon[it.name] = name
		if name != it.name {
			result.Findings = append(result.Findings, Finding{
				Service:     name,
				Field:       "name",
				Disposition: Changed,
				Summary:     fmt.Sprintf("The service is named %s.", name),
				Reason:      fmt.Sprintf("Compose name %s is not a DNS label.", it.name),
			})
		}
		if engine, _, ok := dataImage(it.service.Image); ok {
			engines[name] = engine
		}
	}

	for _, it := range items {
		name, ok := canon[it.name]
		if !ok {
			continue
		}
		if _, isData := engines[name]; isData {
			attachment, findings := convertData(it.service, name)
			if result.Spec.Attachments == nil {
				result.Spec.Attachments = map[string]spec.Attachment{}
			}
			result.Spec.Attachments[name] = attachment
			result.Findings = append(result.Findings, findings...)
			continue
		}
		var schedule string
		if it.job != nil {
			var extra []Finding
			var keep bool
			schedule, extra, keep = jobSchedule(*it.job, name)
			result.Findings = append(result.Findings, extra...)
			if !keep {
				continue
			}
		}
		svc, findings := convertService(it.service, name, dir, engines, canon)
		if it.job != nil {
			svc.Schedule = schedule
			if svc.Replicas != 1 {
				findings = append(findings, Finding{
					Service:     name,
					Field:       "deploy.replicas",
					Disposition: Changed,
					Summary:     "A cron process runs as one copy.",
				})
				svc.Replicas = 1
			}
			if svc.Port != 0 {
				findings = append(findings, Finding{
					Service:     name,
					Field:       "ports",
					Disposition: Changed,
					Summary:     "The schedule makes this a cron process, so the port is not published.",
				})
				if !slices.Contains(svc.Expose, svc.Port) {
					svc.Expose = append(svc.Expose, svc.Port)
					slices.Sort(svc.Expose)
				}
				svc.Port = 0
			}
		}
		if result.Spec.Services == nil {
			result.Spec.Services = map[string]spec.Service{}
		}
		result.Spec.Services[name] = svc
		result.Findings = append(result.Findings, findings...)
	}
	result.Findings = append(result.Findings, renameHosts(&result.Spec, canon)...)
	return result
}

func canonOf(canon map[string]string, name string) (string, bool) {
	for original, mapped := range canon {
		if mapped == name {
			return original, true
		}
	}
	return "", false
}

func dnsName(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(name) {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !ok {
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
			continue
		}
		b.WriteRune(r)
		prevDash = false
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 63 {
		out = strings.Trim(out[:63], "-")
	}
	if out == "" {
		return "app"
	}
	return out
}

func sortedKeys[M ~map[string]V, V any](m M) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

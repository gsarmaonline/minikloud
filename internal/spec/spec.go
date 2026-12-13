// Package spec is the canonical description of an app.
//
// Importers (compose, and later a Procfile or Kubernetes manifests) only
// produce a Spec. The platform deploys that spec and nothing else, and the
// same YAML can be exported and imported again. A spec says what the app is:
// its processes, plain config, secret names, and the data services it attaches
// to. Where it runs, and the secret values kept outside a repository, are not
// part of the model.
package spec

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"minikloud/internal/resource"
	"minikloud/internal/secretstore"
)

// Size is a resource preset. Importers map CPU and memory requests onto one
// of these rather than carrying arbitrary limits.
type Size string

const (
	SizeSmall  Size = "small"
	SizeMedium Size = "medium"
	SizeLarge  Size = "large"
)

// Preset is the CPU and memory a size runs with.
type Preset struct {
	Size     Size
	MilliCPU int
	Memory   int64
}

// Presets is the full size list, smallest first.
var Presets = []Preset{
	{Size: SizeSmall, MilliCPU: 500, Memory: 512 << 20},
	{Size: SizeMedium, MilliCPU: 1000, Memory: 1 << 30},
	{Size: SizeLarge, MilliCPU: 2000, Memory: 2 << 30},
}

// Preset returns the resources for a size.
func (s Size) Preset() (Preset, bool) {
	for _, p := range Presets {
		if p.Size == s {
			return p, true
		}
	}
	return Preset{}, false
}

// NearestSize picks the preset closest to the requested CPU and memory.
// A zero argument is ignored, so a memory-only request is matched on memory.
// Both zero returns small. exact is true when every requested axis equals
// the preset. On a tie the larger preset wins, so a request is not given
// less than an equally close larger size.
func NearestSize(milliCPU int, memory int64) (size Size, exact bool) {
	if milliCPU <= 0 && memory <= 0 {
		return SizeSmall, true
	}
	best := Presets[0]
	bestDist := distance(milliCPU, memory, best)
	for _, p := range Presets[1:] {
		d := distance(milliCPU, memory, p)
		if d <= bestDist {
			best = p
			bestDist = d
		}
	}
	exact = (milliCPU == 0 || milliCPU == best.MilliCPU) && (memory == 0 || memory == best.Memory)
	return best.Size, exact
}

func distance(milliCPU int, memory int64, p Preset) float64 {
	var d float64
	if milliCPU > 0 {
		delta := float64(milliCPU-p.MilliCPU) / float64(p.MilliCPU)
		d += delta * delta
	}
	if memory > 0 {
		delta := float64(memory-p.Memory) / float64(p.Memory)
		d += delta * delta
	}
	return d
}

// Engine is a managed data service.
type Engine string

const (
	EnginePostgres Engine = "postgres"
	EngineMySQL    Engine = "mysql"
	EngineMariaDB  Engine = "mariadb"
	EngineRedis    Engine = "redis"
	EngineValkey   Engine = "valkey"
	// EngineS3 is S3-compatible object storage that runs in the cluster, on
	// RustFS. Username is its access key, Password its secret key, and
	// Database the name of the bucket it creates.
	EngineS3 Engine = "s3"
)

// Provisionable reports whether minikloud can create this engine.
// MySQL, MariaDB and Valkey are recognized so an import can name them, and
// they are not created until that engine exists.
func (e Engine) Provisionable() bool {
	return e == EnginePostgres || e == EngineRedis || e == EngineS3
}

// Port is the port other services use to reach the engine.
func (e Engine) Port() int {
	switch e {
	case EnginePostgres:
		return 5432
	case EngineMySQL, EngineMariaDB:
		return 3306
	case EngineRedis, EngineValkey:
		return 6379
	case EngineS3:
		return 9000
	default:
		return 0
	}
}

func (e Engine) known() bool {
	switch e {
	case EnginePostgres, EngineMySQL, EngineMariaDB, EngineRedis, EngineValkey, EngineS3:
		return true
	default:
		return false
	}
}

// Spec is one app. Data services are attachments: the app names them and
// receives connection variables, and deleting the app does not describe
// deleting the data.
type Spec struct {
	Name        string                `yaml:"name"`
	Services    map[string]Service    `yaml:"services,omitempty"`
	Config      map[string]string     `yaml:"config,omitempty"`
	Secrets     map[string]string     `yaml:"secrets,omitempty"`
	Attachments map[string]Attachment `yaml:"attachments,omitempty"`
	// Resources are things a cloud account makes for the app, such as a bucket
	// or a managed database, each a Terraform module.
	Resources map[string]Resource `yaml:"resources,omitempty"`
	// Release runs once per deploy, in the app image, before the new
	// processes start.
	Release []string `yaml:"release,omitempty"`
	// Envs are the environments this app differs in, by name. An app
	// deployed to an environment runs the spec with that one's overrides
	// applied.
	Envs map[string]Override `yaml:"envs,omitempty"`
}

// Service is one stateless process. A schedule makes it a cron process, a
// port makes it a web process, and otherwise it is a worker.
//
// Config and Secrets on a service are that process's variables. The same
// fields on Spec apply to every process; a service value wins when both set
// the same name.
type Service struct {
	Image string `yaml:"image,omitempty"`
	// Build makes minikloud build the image from a Git repository on each
	// deploy, instead of pulling Image. Set one of the two.
	Build      *Build   `yaml:"build,omitempty"`
	Command    []string `yaml:"command,omitempty"`
	Entrypoint []string `yaml:"entrypoint,omitempty"`
	Port       int      `yaml:"port,omitempty"`
	Expose     []int    `yaml:"expose,omitempty"`
	// Domains are the host names that reach this web process from outside
	// the cluster. They need DNS that points at the cluster's nodes.
	Domains   []string          `yaml:"domains,omitempty"`
	Health    *Health           `yaml:"health,omitempty"`
	Replicas  int               `yaml:"replicas,omitempty"`
	Size      Size              `yaml:"size,omitempty"`
	Schedule  string            `yaml:"schedule,omitempty"`
	DependsOn []string          `yaml:"depends_on,omitempty"`
	Config    map[string]string `yaml:"config,omitempty"`
	Secrets   map[string]string `yaml:"secrets,omitempty"`
	Files     []File            `yaml:"files,omitempty"`
}

// Build says how to build a service's image from a Git repository. The build
// runs in the cluster, from the repository's Dockerfile.
type Build struct {
	// Repo is an http(s) URL of a Git repository.
	Repo string `yaml:"repo"`
	// Ref is a branch, tag or commit. Empty is the default branch.
	Ref string `yaml:"ref,omitempty"`
	// Dir is the build context inside the repository. Empty is the root.
	Dir string `yaml:"dir,omitempty"`
	// Dockerfile is its path inside Dir. Empty is "Dockerfile".
	Dockerfile string `yaml:"dockerfile,omitempty"`
	// Token is an access token for a private repository. Like a secret, it
	// is kept by minikloud and left out of the public form of the spec.
	Token string `yaml:"token,omitempty"`
}

// Kind is the process kind implied by the fields that are set.
type Kind string

const (
	KindWeb    Kind = "web"
	KindWorker Kind = "worker"
	KindCron   Kind = "cron"
)

// Kind reports how the process runs.
func (s Service) Kind() Kind {
	switch {
	case s.Schedule != "":
		return KindCron
	case s.Port != 0:
		return KindWeb
	default:
		return KindWorker
	}
}

// Health is the readiness check. Path is an HTTP path; Command is a process.
type Health struct {
	Path    string   `yaml:"path,omitempty"`
	Command []string `yaml:"command,omitempty"`
}

// File is a config file mounted into the container.
type File struct {
	Path    string `yaml:"path"`
	Content string `yaml:"content"`
}

// Attachment is a data service the app uses. An empty password means
// minikloud generates one when the engine requires it (Postgres) and means
// no password when it does not (Redis).
type Attachment struct {
	Engine   Engine `yaml:"engine"`
	Version  string `yaml:"version,omitempty"`
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password,omitempty"`
	Database string `yaml:"database,omitempty"`
	// Backup tunes the scheduled backup. Without it, a Postgres or Redis
	// attachment is backed up every night and the last 7 backups are kept.
	Backup *Backup `yaml:"backup,omitempty"`
}

// Resource is something a cloud account makes for the app. Kind says what it
// is, and which module makes it follows from the account's provider, unless
// Module names one. Expose maps the module's outputs onto the app's
// variables: the key is the variable, the value the output.
type Resource struct {
	Kind    string `yaml:"kind"`
	Account string `yaml:"account,omitempty"`
	Module  string `yaml:"module,omitempty"`
	// Vars are the module's inputs. They are plain text, so a secret does not
	// belong here.
	Vars   map[string]string `yaml:"vars,omitempty"`
	Expose map[string]string `yaml:"expose,omitempty"`
}

// Backup defaults, used where an attachment does not set them.
const (
	DefaultBackupSchedule = "0 2 * * *"
	DefaultBackupKeep     = 7
	maxBackupKeep         = 365
)

// Backup is the backup policy of one attachment. Backups are files on a
// volume in the app's namespace, so they are deleted with the app.
type Backup struct {
	// Schedule is a five-field cron expression in UTC.
	Schedule string `yaml:"schedule,omitempty"`
	// Keep is how many backups to keep; the oldest are deleted.
	Keep int `yaml:"keep,omitempty"`
	// Off turns scheduled backups off for this attachment.
	Off bool `yaml:"off,omitempty"`
	// NoVerify turns off the weekly test that restores the newest backup
	// into a scratch database. A test can still be started by hand.
	NoVerify bool `yaml:"no_verify,omitempty"`
}

// BackupPolicy is the schedule and retention an attachment runs with, and
// whether it is backed up at all. Only engines minikloud can create are.
func (a Attachment) BackupPolicy() (schedule string, keep int, on bool) {
	// Objects are not dumped: s3 has no backup yet.
	if !a.Engine.Provisionable() || a.Engine == EngineS3 || (a.Backup != nil && a.Backup.Off) {
		return "", 0, false
	}
	schedule, keep = DefaultBackupSchedule, DefaultBackupKeep
	if a.Backup != nil {
		if a.Backup.Schedule != "" {
			schedule = a.Backup.Schedule
		}
		if a.Backup.Keep > 0 {
			keep = a.Backup.Keep
		}
	}
	return schedule, keep, true
}

var (
	resourceVar = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	hostName    = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)
	s3Version   = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	majorNum    = regexp.MustCompile(`^[0-9]+$`)
	cronChar    = regexp.MustCompile(`^[0-9*/,-]+$`)
	// These reach a shell and a URL fragment, so they are kept narrow.
	buildRepo = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~%+@-]+)+/?$`)
	buildRef  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	buildPath = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]{0,199}$`)
	buildTok  = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{1,500}$`)
)

// Problems is a validation failure listing everything wrong with a spec.
type Problems []string

func (p Problems) Error() string {
	return "invalid spec: " + strings.Join(p, "; ")
}

// Validate checks the shape of a spec. A spec can be incomplete (an image
// still missing, an engine that is not provisionable yet) and still be valid.
// Ready reports whether it can be deployed.
func (s Spec) Validate() error {
	var problems Problems
	if !dnsLabel.MatchString(s.Name) {
		problems = append(problems, fmt.Sprintf("name %q is not a DNS label", s.Name))
	}
	names := make([]string, 0, len(s.Services))
	for name := range s.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		svc := s.Services[name]
		if !dnsLabel.MatchString(name) {
			problems = append(problems, fmt.Sprintf("service %q is not a DNS label", name))
		}
		if _, ok := s.Attachments[name]; ok {
			problems = append(problems, fmt.Sprintf("service %q has the same name as an attachment", name))
		}
		problems = append(problems, validateService(name, svc)...)
		problems = append(problems, validateEnv("service "+name+" config", svc.Config)...)
		problems = append(problems, validateEnv("service "+name+" secret", svc.Secrets)...)
		for key := range svc.Secrets {
			if _, ok := svc.Config[key]; ok {
				problems = append(problems, fmt.Sprintf("service %q variable %q is both config and a secret", name, key))
			}
		}
		for _, dep := range svc.DependsOn {
			if _, ok := s.Services[dep]; !ok {
				problems = append(problems, fmt.Sprintf("service %q depends on unknown service %q", name, dep))
			}
		}
	}
	problems = append(problems, cycles(s.Services)...)
	owner := map[string]string{}
	for _, name := range names {
		for _, d := range s.Services[name].Domains {
			if prev, ok := owner[d]; ok {
				problems = append(problems, fmt.Sprintf("domain %q is used by services %q and %q", d, prev, name))
			}
			owner[d] = name
		}
	}

	attachments := make([]string, 0, len(s.Attachments))
	for name := range s.Attachments {
		attachments = append(attachments, name)
	}
	sort.Strings(attachments)
	for _, name := range attachments {
		a := s.Attachments[name]
		if !dnsLabel.MatchString(name) {
			problems = append(problems, fmt.Sprintf("attachment %q is not a DNS label", name))
		}
		if !a.Engine.known() {
			problems = append(problems, fmt.Sprintf("attachment %q has unknown engine %q", name, a.Engine))
		}
		if b := a.Backup; b != nil {
			if b.Schedule != "" && !validCron(b.Schedule) {
				problems = append(problems, fmt.Sprintf("attachment %q has backup schedule %q", name, b.Schedule))
			}
			if b.Keep < 0 || b.Keep > maxBackupKeep {
				problems = append(problems, fmt.Sprintf("attachment %q keeps %d backups; use 1 to %d", name, b.Keep, maxBackupKeep))
			}
		}
		if a.Engine == EngineS3 {
			if a.Version != "" && !s3Version.MatchString(a.Version) {
				problems = append(problems, fmt.Sprintf("attachment %q version %q is not a RustFS version, like 1.0.7", name, a.Version))
			}
		} else if a.Version != "" && !majorNum.MatchString(a.Version) {
			problems = append(problems, fmt.Sprintf("attachment %q version %q is not a major version", name, a.Version))
		}
	}
	problems = append(problems, s.validateResources()...)
	problems = append(problems, validateEnv("config", s.Config)...)
	problems = append(problems, validateEnv("secret", s.Secrets)...)
	for key := range s.Secrets {
		if _, ok := s.Config[key]; ok {
			problems = append(problems, fmt.Sprintf("variable %q is both config and a secret", key))
		}
	}
	problems = append(problems, s.validateEnvs()...)
	for i, arg := range s.Release {
		if arg == "" {
			problems = append(problems, fmt.Sprintf("release command %d is empty", i))
		}
	}
	if len(problems) > 0 {
		return problems
	}
	return nil
}

func validateService(name string, svc Service) Problems {
	var problems Problems
	prefix := "service " + name
	if svc.Replicas < 1 {
		problems = append(problems, prefix+" has no replicas")
	}
	if _, ok := svc.Size.Preset(); !ok {
		problems = append(problems, prefix+fmt.Sprintf(" has unknown size %q", svc.Size))
	}
	if svc.Port < 0 || svc.Port > 65535 {
		problems = append(problems, prefix+fmt.Sprintf(" has port %d", svc.Port))
	}
	for _, p := range svc.Expose {
		if p < 1 || p > 65535 {
			problems = append(problems, prefix+fmt.Sprintf(" exposes port %d", p))
		}
		if p == svc.Port {
			problems = append(problems, prefix+fmt.Sprintf(" exposes its own port %d", p))
		}
	}
	problems = append(problems, validateBuild(prefix, svc)...)
	if svc.Schedule != "" && svc.Port != 0 {
		problems = append(problems, prefix+" is a cron process and also publishes a port")
	}
	if svc.Schedule != "" && svc.Replicas != 1 {
		problems = append(problems, prefix+" is a cron process with more than one replica")
	}
	if svc.Schedule != "" && !validCron(svc.Schedule) {
		problems = append(problems, prefix+fmt.Sprintf(" has schedule %q", svc.Schedule))
	}
	if svc.Health != nil {
		if svc.Health.Path == "" && len(svc.Health.Command) == 0 {
			problems = append(problems, prefix+" has an empty health check")
		}
		if svc.Health.Path != "" && len(svc.Health.Command) > 0 {
			problems = append(problems, prefix+" has both a health path and a health command")
		}
		if svc.Health.Path != "" && !strings.HasPrefix(svc.Health.Path, "/") {
			problems = append(problems, prefix+fmt.Sprintf(" has health path %q", svc.Health.Path))
		}
	}
	if len(svc.Domains) > 0 && svc.Port == 0 {
		problems = append(problems, prefix+" has domains and no port")
	}
	for _, d := range svc.Domains {
		if len(d) > 253 || !hostName.MatchString(d) {
			problems = append(problems, prefix+fmt.Sprintf(" has domain %q, which is not a lowercase host name", d))
		}
	}
	for _, f := range svc.Files {
		if f.Path == "" || !strings.HasPrefix(f.Path, "/") {
			problems = append(problems, prefix+fmt.Sprintf(" has file path %q", f.Path))
		}
	}
	seen := map[string]bool{}
	for _, dep := range svc.DependsOn {
		if seen[dep] {
			problems = append(problems, prefix+fmt.Sprintf(" depends on %q twice", dep))
		}
		seen[dep] = true
		if dep == name {
			problems = append(problems, prefix+" depends on itself")
		}
	}
	return problems
}

func validateBuild(prefix string, svc Service) Problems {
	b := svc.Build
	if b == nil {
		return nil
	}
	var problems Problems
	if svc.Image != "" {
		problems = append(problems, prefix+" has both an image and a build")
	}
	if !buildRepo.MatchString(b.Repo) {
		problems = append(problems, prefix+fmt.Sprintf(" builds from %q; use an http(s) repository URL such as https://github.com/org/repo.git", b.Repo))
	}
	if b.Ref != "" && (!buildRef.MatchString(b.Ref) || strings.Contains(b.Ref, "..")) {
		problems = append(problems, prefix+fmt.Sprintf(" builds ref %q, which is not a branch, tag or commit name", b.Ref))
	}
	for what, p := range map[string]string{"dir": b.Dir, "dockerfile": b.Dockerfile} {
		if p != "" && (!buildPath.MatchString(p) || strings.Contains(p, "..") || strings.HasPrefix(p, "/")) {
			problems = append(problems, prefix+fmt.Sprintf(" has build %s %q; use a path inside the repository", what, p))
		}
	}
	if b.Token != "" && !buildTok.MatchString(b.Token) {
		problems = append(problems, prefix+" has a build token with characters an access token does not use")
	}
	return problems
}

func validateEnv(kind string, values map[string]string) Problems {
	var problems Problems
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !envName.MatchString(key) {
			problems = append(problems, fmt.Sprintf("%s %q is not an environment variable name", kind, key))
		}
		if strings.HasSuffix(kind, "secret") && secretstore.IsRef(values[key]) {
			if _, err := secretstore.ParseRef(values[key]); err != nil {
				problems = append(problems, fmt.Sprintf("%s %q: %v", kind, key, err))
			}
		}
	}
	return problems
}

func validCron(schedule string) bool {
	fields := strings.Fields(schedule)
	if len(fields) != 5 {
		return false
	}
	for _, f := range fields {
		if !cronChar.MatchString(f) {
			return false
		}
	}
	return true
}

func cycles(services map[string]Service) Problems {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var problems Problems
	var visit func(string) bool
	visit = func(name string) bool {
		if color[name] == gray {
			return true
		}
		if color[name] == black {
			return false
		}
		color[name] = gray
		svc, ok := services[name]
		if ok {
			for _, dep := range svc.DependsOn {
				if visit(dep) {
					problems = append(problems, fmt.Sprintf("service %q is part of a dependency cycle", name))
					color[name] = black
					return true
				}
			}
		}
		color[name] = black
		return false
	}
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		visit(name)
	}
	return problems
}

// Ready reports whether the spec can be deployed: it is valid, every process
// has an image, and every attachment can be created.
func (s Spec) Ready() error {
	if err := s.Validate(); err != nil {
		return err
	}
	var problems Problems
	if len(s.Services) == 0 {
		problems = append(problems, "app has no services")
	}
	names := make([]string, 0, len(s.Services))
	for name := range s.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if svc := s.Services[name]; svc.Image == "" && svc.Build == nil {
			problems = append(problems, fmt.Sprintf("service %q has no image or build", name))
		}
	}
	attachments := make([]string, 0, len(s.Attachments))
	for name := range s.Attachments {
		attachments = append(attachments, name)
	}
	sort.Strings(attachments)
	for _, name := range attachments {
		a := s.Attachments[name]
		if !a.Engine.Provisionable() {
			problems = append(problems, fmt.Sprintf("attachment %q uses %s, which is not available yet", name, a.Engine))
		}
		if a.Version == "" {
			problems = append(problems, fmt.Sprintf("attachment %q has no version", name))
		}
	}
	if len(problems) > 0 {
		return problems
	}
	return nil
}

// validateResources checks the shape of the resources. Whether a provider
// has a module for a kind is known only with the account, and is checked when
// the app is saved.
func (s Spec) validateResources() Problems {
	var problems Problems
	names := make([]string, 0, len(s.Resources))
	for name := range s.Resources {
		names = append(names, name)
	}
	sort.Strings(names)
	exposed := map[string]string{}
	for _, name := range names {
		r := s.Resources[name]
		prefix := "resource " + name
		if !dnsLabel.MatchString(name) {
			problems = append(problems, fmt.Sprintf("resource %q is not a DNS label", name))
		}
		if _, ok := s.Attachments[name]; ok {
			problems = append(problems, prefix+" has the same name as an attachment")
		}
		if _, ok := s.Services[name]; ok {
			problems = append(problems, prefix+" has the same name as a service")
		}
		if !resource.Kind(r.Kind).Known() {
			problems = append(problems, prefix+fmt.Sprintf(" has unknown kind %q", r.Kind))
		}
		for k := range r.Vars {
			if !resourceVar.MatchString(k) {
				problems = append(problems, prefix+fmt.Sprintf(" has variable %q", k))
			}
		}
		keys := make([]string, 0, len(r.Expose))
		for k := range r.Expose {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !envName.MatchString(k) {
				problems = append(problems, prefix+fmt.Sprintf(" exposes to %q, which is not a variable name", k))
			}
			if r.Expose[k] == "" {
				problems = append(problems, prefix+fmt.Sprintf(" exposes nothing to %q", k))
			}
			if prev, ok := exposed[k]; ok {
				problems = append(problems, fmt.Sprintf("variable %q is given by resources %q and %q", k, prev, name))
			}
			exposed[k] = name
			if _, ok := s.Config[k]; ok {
				problems = append(problems, prefix+fmt.Sprintf(" exposes %q, which is also config", k))
			}
			if _, ok := s.Secrets[k]; ok {
				problems = append(problems, prefix+fmt.Sprintf(" exposes %q, which is also a secret", k))
			}
		}
	}
	envs := make([]string, 0, len(s.Envs))
	for env := range s.Envs {
		envs = append(envs, env)
	}
	sort.Strings(envs)
	for _, env := range envs {
		for name, ro := range s.Envs[env].Resources {
			if _, ok := s.Resources[name]; !ok {
				problems = append(problems, fmt.Sprintf("environment %q changes resource %q, which the app does not have", env, name))
			}
			for k := range ro.Vars {
				if !resourceVar.MatchString(k) {
					problems = append(problems, fmt.Sprintf("environment %q has variable %q for resource %q", env, k, name))
				}
			}
		}
	}
	return problems
}

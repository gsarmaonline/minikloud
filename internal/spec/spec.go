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
)

// Provisionable reports whether minikloud can create this engine.
// MySQL, MariaDB and Valkey are recognized so an import can name them, and
// they are not created until that engine exists.
func (e Engine) Provisionable() bool {
	return e == EnginePostgres || e == EngineRedis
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
	default:
		return 0
	}
}

func (e Engine) known() bool {
	switch e {
	case EnginePostgres, EngineMySQL, EngineMariaDB, EngineRedis, EngineValkey:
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
	// Release runs once per deploy, in the app image, before the new
	// processes start.
	Release []string `yaml:"release,omitempty"`
}

// Service is one stateless process. A schedule makes it a cron process, a
// port makes it a web process, and otherwise it is a worker.
//
// Config and Secrets on a service are that process's variables. The same
// fields on Spec apply to every process; a service value wins when both set
// the same name.
type Service struct {
	Image      string   `yaml:"image,omitempty"`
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
}

// BackupPolicy is the schedule and retention an attachment runs with, and
// whether it is backed up at all. Only engines minikloud can create are.
func (a Attachment) BackupPolicy() (schedule string, keep int, on bool) {
	if !a.Engine.Provisionable() || (a.Backup != nil && a.Backup.Off) {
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
	hostName = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	envName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	majorNum = regexp.MustCompile(`^[0-9]+$`)
	cronChar = regexp.MustCompile(`^[0-9*/,-]+$`)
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
		if a.Version != "" && !majorNum.MatchString(a.Version) {
			problems = append(problems, fmt.Sprintf("attachment %q version %q is not a major version", name, a.Version))
		}
	}
	problems = append(problems, validateEnv("config", s.Config)...)
	problems = append(problems, validateEnv("secret", s.Secrets)...)
	for key := range s.Secrets {
		if _, ok := s.Config[key]; ok {
			problems = append(problems, fmt.Sprintf("variable %q is both config and a secret", key))
		}
	}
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
		if s.Services[name].Image == "" {
			problems = append(problems, fmt.Sprintf("service %q has no image", name))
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

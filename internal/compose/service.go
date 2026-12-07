package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"

	"minikloud/internal/spec"
)

var (
	httpPath = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1)(?::\d+)?(/[^\s'"]*)`)
	userinfo = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)
)

const maxConfigFile = 1 << 20

func convertService(svc types.ServiceConfig, name, dir string, data map[string]spec.Engine, canon map[string]string) (spec.Service, []Finding) {
	out := spec.Service{Replicas: 1, Size: spec.SizeSmall}
	var findings []Finding

	findings = append(findings, profileFinding(svc, name)...)
	findings = append(findings, blockerFindings(svc, name)...)

	if svc.Build != nil && svc.Image == "" {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "build",
			Disposition: NeedsInput,
			Summary:     "Enter the image to run.",
			Reason:      "minikloud does not build images yet. Build it elsewhere and enter the image name.",
		})
	} else if svc.Build != nil {
		out.Image = svc.Image
		findings = append(findings, Finding{
			Service:     name,
			Field:       "build",
			Disposition: Changed,
			Summary:     fmt.Sprintf("The build is skipped. The image %s is used.", svc.Image),
			Reason:      "minikloud does not build images yet.",
		})
	} else {
		out.Image = svc.Image
		findings = append(findings, Finding{
			Service:     name,
			Field:       "image",
			Disposition: Mapped,
			Summary:     fmt.Sprintf("Image %s.", svc.Image),
		})
	}

	if len(svc.Command) > 0 {
		out.Command = append([]string{}, svc.Command...)
		findings = append(findings, Finding{
			Service:     name,
			Field:       "command",
			Disposition: Mapped,
			Summary:     "The command is kept.",
		})
	}
	if len(svc.Entrypoint) > 0 {
		out.Entrypoint = append([]string{}, svc.Entrypoint...)
		findings = append(findings, Finding{
			Service:     name,
			Field:       "entrypoint",
			Disposition: Mapped,
			Summary:     "The entrypoint is kept.",
		})
	}

	out.Port, out.Expose, findings = ports(svc, name, out.Port, out.Expose, findings)
	if health, healthFindings := healthcheck(svc, name); health != nil || len(healthFindings) > 0 {
		out.Health = health
		findings = append(findings, healthFindings...)
	}
	out.DependsOn, findings = dependencies(svc, name, data, canon, findings)
	out.Replicas, findings = replicas(svc, name, findings)
	out.Size, findings = resources(svc, name, findings)
	out.Config, out.Secrets, findings = environment(svc, name, findings)
	out.Files, findings = volumes(svc, name, dir, findings)

	if svc.Restart == types.RestartPolicyNo {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "restart",
			Disposition: Changed,
			Summary:     "The process is restarted when it stops.",
			Reason:      "restart: no is not kept.",
		})
	}
	return out, findings
}

func profileFinding(svc types.ServiceConfig, name string) []Finding {
	if len(svc.Profiles) == 0 {
		return nil
	}
	profiles := append([]string{}, svc.Profiles...)
	slices.Sort(profiles)
	return []Finding{{
		Service:     name,
		Field:       "profiles",
		Disposition: Changed,
		Summary:     "Profiles " + strings.Join(profiles, ", ") + " are included.",
		Reason:      "minikloud has no profiles, so this service is always deployed.",
	}}
}

func blockerFindings(svc types.ServiceConfig, name string) []Finding {
	var findings []Finding
	add := func(field, summary, reason string) {
		findings = append(findings, Finding{
			Service:     name,
			Field:       field,
			Disposition: Unsupported,
			Blocker:     true,
			Summary:     summary,
			Reason:      reason,
		})
	}
	if svc.Privileged {
		add("privileged", "A privileged process is not supported.", "The service would run with full access to the node.")
	}
	switch {
	case svc.NetworkMode == "host":
		add("network_mode", "Host networking is not supported.", "The service would share the node's network.")
	case strings.HasPrefix(svc.NetworkMode, "container:"), strings.HasPrefix(svc.NetworkMode, "service:"):
		add("network_mode", "Sharing another container's network is not supported.", "network_mode is "+svc.NetworkMode+".")
	}
	if len(svc.Devices) > 0 || len(svc.DeviceCgroupRules) > 0 {
		add("devices", "Devices are not supported.", "A service cannot use a node device.")
	}
	if len(svc.CapAdd) > 0 {
		add("cap_add", "Extra capabilities are not supported.", "Capabilities: "+strings.Join(svc.CapAdd, ", ")+".")
	}
	if len(svc.Gpus) > 0 || resourceDevices(svc) {
		add("gpus", "GPUs are not supported.", "")
	}
	if svc.Pid == "host" {
		add("pid", "Sharing the node process namespace is not supported.", "")
	}
	if svc.Ipc == "host" {
		add("ipc", "Sharing the node IPC namespace is not supported.", "")
	}
	if svc.Runtime != "" {
		add("runtime", "A custom runtime is not supported.", "Runtime "+svc.Runtime+" is not used.")
	}
	return findings
}

func resourceDevices(svc types.ServiceConfig) bool {
	if svc.Deploy == nil {
		return false
	}
	for _, res := range []*types.Resource{svc.Deploy.Resources.Limits, svc.Deploy.Resources.Reservations} {
		if res != nil && len(res.Devices) > 0 {
			return true
		}
	}
	return false
}

func ports(svc types.ServiceConfig, name string, port int, expose []int, findings []Finding) (int, []int, []Finding) {
	var published []int
	for _, p := range svc.Ports {
		target := int(p.Target)
		if target == 0 {
			if n, err := strconv.Atoi(p.Published); err == nil {
				target = n
			}
		}
		if target == 0 {
			continue
		}
		if p.Protocol == "udp" {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "ports",
				Disposition: Unsupported,
				Summary:     fmt.Sprintf("UDP port %d is not published.", target),
			})
			continue
		}
		if p.Published == "" {
			expose = appendPort(expose, target)
			continue
		}
		published = append(published, target)
	}
	for _, raw := range svc.Expose {
		n, err := strconv.Atoi(raw)
		if err != nil {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "expose",
				Disposition: Unsupported,
				Summary:     fmt.Sprintf("Exposed port %q is not a number.", raw),
			})
			continue
		}
		expose = appendPort(expose, n)
	}
	switch len(published) {
	case 0:
		findings = append(findings, Finding{
			Service:     name,
			Field:       "ports",
			Disposition: Mapped,
			Summary:     "No port is published, so this is a worker.",
			Reason:      "Exposed ports stay reachable inside the app.",
		})
	case 1:
		port = published[0]
		expose = removePort(expose, port)
		findings = append(findings, Finding{
			Service:     name,
			Field:       "ports",
			Disposition: Mapped,
			Summary:     fmt.Sprintf("Port %d is published, so this is a web process.", port),
		})
	default:
		port = published[0]
		for _, extra := range published[1:] {
			expose = appendPort(expose, extra)
		}
		expose = removePort(expose, port)
		findings = append(findings, Finding{
			Service:     name,
			Field:       "ports",
			Disposition: Changed,
			Summary:     fmt.Sprintf("Port %d is published. %s stay reachable only inside the app.", port, portList(published[1:])),
			Reason:      "minikloud publishes one port.",
		})
	}
	slices.Sort(expose)
	return port, expose, findings
}

func appendPort(ports []int, port int) []int {
	if slices.Contains(ports, port) {
		return ports
	}
	return append(ports, port)
}

func removePort(ports []int, port int) []int {
	return slices.DeleteFunc(ports, func(p int) bool { return p == port })
}

func portList(ports []int) string {
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ", ")
}

func healthcheck(svc types.ServiceConfig, name string) (*spec.Health, []Finding) {
	if svc.HealthCheck == nil {
		return nil, nil
	}
	if svc.HealthCheck.Disable || (len(svc.HealthCheck.Test) == 1 && svc.HealthCheck.Test[0] == "NONE") {
		return nil, []Finding{{
			Service:     name,
			Field:       "healthcheck",
			Disposition: Mapped,
			Summary:     "The health check is off.",
		}}
	}
	test := append([]string{}, svc.HealthCheck.Test...)
	var findings []Finding
	if svc.HealthCheck.Interval != nil || svc.HealthCheck.Timeout != nil || svc.HealthCheck.Retries != nil {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "healthcheck",
			Disposition: Changed,
			Summary:     "minikloud uses its own timing for the readiness check.",
			Reason:      "The interval, timeout and retries are not copied.",
		})
	}
	if len(test) == 0 {
		return nil, append(findings, Finding{
			Service:     name,
			Field:       "healthcheck",
			Disposition: NeedsInput,
			Summary:     "The health check has no test.",
		})
	}
	joined := strings.Join(test, " ")
	if m := httpPath.FindStringSubmatch(joined); m != nil {
		path := m[1]
		if path == "" {
			path = "/"
		}
		findings = append(findings, Finding{
			Service:     name,
			Field:       "healthcheck",
			Disposition: Mapped,
			Summary:     "The readiness check is GET " + path + ".",
		})
		return &spec.Health{Path: path}, findings
	}
	// CMD is an exec list. CMD-SHELL is one shell string, so it runs
	// through sh -c; as an exec list its whole text would be the program.
	command := test
	switch test[0] {
	case "CMD":
		command = test[1:]
	case "CMD-SHELL":
		command = []string{"sh", "-c", strings.Join(test[1:], " ")}
	}
	findings = append(findings, Finding{
		Service:     name,
		Field:       "healthcheck",
		Disposition: Mapped,
		Summary:     "The readiness check is a command.",
	})
	return &spec.Health{Command: command}, findings
}

func dependencies(svc types.ServiceConfig, name string, data map[string]spec.Engine, canon map[string]string, findings []Finding) ([]string, []Finding) {
	if len(svc.DependsOn) == 0 {
		return nil, findings
	}
	var deps []string
	names := sortedKeys(svc.DependsOn)
	for _, dep := range names {
		target, ok := canon[dep]
		if !ok {
			target = dnsName(dep)
		}
		item := svc.DependsOn[dep]
		if _, isData := data[target]; isData {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "depends_on",
				Disposition: Changed,
				Summary:     fmt.Sprintf("%s is a managed database, so it is not part of the start order.", target),
				Reason:      fmt.Sprintf("The hostname %s still works.", target),
			})
			continue
		}
		deps = append(deps, target)
		switch item.Condition {
		case "", types.ServiceConditionHealthy:
			findings = append(findings, Finding{
				Service:     name,
				Field:       "depends_on",
				Disposition: Mapped,
				Summary:     fmt.Sprintf("Starts after %s is ready.", target),
			})
		case types.ServiceConditionStarted:
			findings = append(findings, Finding{
				Service:     name,
				Field:       "depends_on",
				Disposition: Changed,
				Summary:     fmt.Sprintf("Starts after %s is ready, not only after it has started.", target),
			})
		case types.ServiceConditionCompletedSuccessfully:
			findings = append(findings, Finding{
				Service:     name,
				Field:       "depends_on",
				Disposition: Changed,
				Summary:     fmt.Sprintf("Starts after %s is ready. It does not wait for %s to exit.", target, target),
			})
		default:
			findings = append(findings, Finding{
				Service:     name,
				Field:       "depends_on",
				Disposition: Changed,
				Summary:     fmt.Sprintf("Starts after %s is ready.", target),
				Reason:      fmt.Sprintf("Condition %s is not copied.", item.Condition),
			})
		}
	}
	slices.Sort(deps)
	return deps, findings
}

func replicas(svc types.ServiceConfig, name string, findings []Finding) (int, []Finding) {
	count := 1
	set := false
	if svc.Scale != nil {
		count = *svc.Scale
		set = true
	} else if svc.Deploy != nil && svc.Deploy.Replicas != nil {
		count = *svc.Deploy.Replicas
		set = true
	}
	if !set {
		return 1, findings
	}
	if count < 1 {
		return 1, append(findings, Finding{
			Service:     name,
			Field:       "deploy.replicas",
			Disposition: Unsupported,
			Blocker:     true,
			Summary:     "Zero replicas is not supported.",
		})
	}
	return count, append(findings, Finding{
		Service:     name,
		Field:       "deploy.replicas",
		Disposition: Mapped,
		Summary:     fmt.Sprintf("%d replicas.", count),
	})
}

func resources(svc types.ServiceConfig, name string, findings []Finding) (spec.Size, []Finding) {
	milli, memory, ok := requestedResources(svc)
	if !ok {
		return spec.SizeSmall, findings
	}
	size, exact := spec.NearestSize(milli, memory)
	preset, _ := size.Preset()
	summary := fmt.Sprintf("%s is size %s.", resourceLabel(milli, memory), size)
	disposition := Mapped
	reason := ""
	if !exact {
		disposition = Changed
		reason = fmt.Sprintf("The nearest preset is %s (%s).", size, resourceLabel(preset.MilliCPU, preset.Memory))
	}
	return size, append(findings, Finding{
		Service:     name,
		Field:       "deploy.resources",
		Disposition: disposition,
		Summary:     summary,
		Reason:      reason,
	})
}

func requestedResources(svc types.ServiceConfig) (int, int64, bool) {
	var milli int
	var memory int64
	if svc.Deploy != nil {
		if res := svc.Deploy.Resources.Limits; res != nil {
			milli = cpuMilli(float64(res.NanoCPUs))
			memory = int64(res.MemoryBytes)
		}
		if res := svc.Deploy.Resources.Reservations; res != nil {
			if milli == 0 {
				milli = cpuMilli(float64(res.NanoCPUs))
			}
			if memory == 0 {
				memory = int64(res.MemoryBytes)
			}
		}
	}
	if milli == 0 {
		milli = cpuMilli(float64(svc.CPUS))
	}
	if memory == 0 {
		memory = int64(svc.MemLimit)
	}
	return milli, memory, milli > 0 || memory > 0
}

func cpuMilli(cpus float64) int {
	if cpus <= 0 {
		return 0
	}
	return int(cpus*1000 + 0.5)
}

func resourceLabel(milli int, memory int64) string {
	var parts []string
	if milli > 0 {
		if milli%1000 == 0 {
			parts = append(parts, fmt.Sprintf("%d CPU", milli/1000))
		} else {
			parts = append(parts, strconv.FormatFloat(float64(milli)/1000, 'f', -1, 64)+" CPU")
		}
	}
	if memory > 0 {
		switch {
		case memory%(1<<30) == 0:
			parts = append(parts, fmt.Sprintf("%d GiB", memory>>30))
		case memory%(1<<20) == 0:
			parts = append(parts, fmt.Sprintf("%d MiB", memory>>20))
		default:
			parts = append(parts, fmt.Sprintf("%d B", memory))
		}
	}
	return strings.Join(parts, " and ")
}

func environment(svc types.ServiceConfig, name string, findings []Finding) (map[string]string, map[string]string, []Finding) {
	if len(svc.Environment) == 0 && len(svc.EnvFiles) == 0 {
		return nil, nil, findings
	}
	config := map[string]string{}
	secrets := map[string]string{}
	var secretNotes []string
	var missing []string
	for _, key := range sortedKeys(svc.Environment) {
		value, ok := svc.Environment[key]
		if !ok || value == nil {
			missing = append(missing, key)
			continue
		}
		if secret, why := secretKey(key, *value); secret {
			secrets[key] = *value
			secretNotes = append(secretNotes, key+" is a secret because "+why)
			continue
		}
		config[key] = *value
	}
	if len(config) == 0 {
		config = nil
	}
	if len(secrets) == 0 {
		secrets = nil
	}
	for _, key := range missing {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "environment",
			Disposition: NeedsInput,
			Summary:     fmt.Sprintf("%s has no value.", key),
			Reason:      "The compose file takes it from the host environment. Set a value.",
		})
	}
	if len(secretNotes) > 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "environment",
			Disposition: Changed,
			Summary:     strings.Join(secretNotes, ". ") + ".",
			Reason:      "Names containing PASSWORD, SECRET, TOKEN or KEY, and values that contain a password, are secrets.",
		})
	} else if len(config) > 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "environment",
			Disposition: Mapped,
			Summary:     "The variables are kept as config.",
		})
	}
	var loaded []string
	for _, file := range svc.EnvFiles {
		if _, err := os.Stat(file.Path); err != nil {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "env_file",
				Disposition: NeedsInput,
				Summary:     "Env file " + filepath.Base(file.Path) + " was not uploaded.",
			})
			continue
		}
		loaded = append(loaded, filepath.Base(file.Path))
	}
	if len(loaded) > 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "env_file",
			Disposition: Mapped,
			Summary:     "Variables from " + strings.Join(loaded, ", ") + " are included.",
		})
	}
	return config, secrets, findings
}

func secretKey(key, value string) (bool, string) {
	upper := strings.ToUpper(key)
	switch {
	case strings.Contains(upper, "PASSWORD"):
		return true, "its name contains PASSWORD"
	case strings.Contains(upper, "SECRET"):
		return true, "its name contains SECRET"
	case strings.Contains(upper, "TOKEN"):
		return true, "its name contains TOKEN"
	case strings.Contains(upper, "KEY"):
		return true, "its name contains KEY"
	case userinfo.MatchString(value):
		return true, "its value contains a password"
	default:
		return false, ""
	}
}

func volumes(svc types.ServiceConfig, name, dir string, findings []Finding) ([]spec.File, []Finding) {
	var files []spec.File
	for _, vol := range svc.Volumes {
		switch vol.Type {
		case types.VolumeTypeBind:
			file, finding, ok := bindFile(vol, name, dir)
			findings = append(findings, finding)
			if ok {
				files = append(files, file)
			}
		case types.VolumeTypeVolume, "":
			if vol.Source == "" {
				// An anonymous volume is new on every docker compose up,
				// so the compose file does not expect its data to last.
				findings = append(findings, Finding{
					Service:     name,
					Field:       "volumes",
					Disposition: Changed,
					Summary:     fmt.Sprintf("The anonymous volume at %s is not mounted.", vol.Target),
					Reason:      "Its data does not last in Compose either.",
				})
				continue
			}
			findings = append(findings, Finding{
				Service:     name,
				Field:       "volumes",
				Disposition: Unsupported,
				Blocker:     true,
				Summary:     fmt.Sprintf("Volume %s at %s cannot be kept.", vol.Source, vol.Target),
				Reason:      "minikloud keeps no data on an app service, so the data would be lost on every restart. Use a managed database, or remove the volume if the data is temporary.",
			})
		default:
			findings = append(findings, Finding{
				Service:     name,
				Field:       "volumes",
				Disposition: Unsupported,
				Summary:     fmt.Sprintf("A %s mount at %s is not used.", vol.Type, vol.Target),
			})
		}
	}
	if len(svc.VolumesFrom) > 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "volumes_from",
			Disposition: Unsupported,
			Summary:     "volumes_from is not supported.",
		})
	}
	return files, findings
}

func bindFile(vol types.ServiceVolumeConfig, name, dir string) (spec.File, Finding, bool) {
	base := Finding{Service: name, Field: "volumes"}
	if vol.Source == "" || vol.Target == "" {
		base.Disposition = NeedsInput
		base.Summary = "A bind mount is missing a path."
		return spec.File{}, base, false
	}
	rel, err := filepath.Rel(dir, vol.Source)
	inside := err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
	if !inside {
		base.Disposition = NeedsInput
		base.Summary = fmt.Sprintf("Bind mount %s was not in the upload.", vol.Source)
		base.Reason = fmt.Sprintf("Upload the file to mount it at %s.", vol.Target)
		return spec.File{}, base, false
	}
	info, err := os.Stat(vol.Source)
	if err != nil {
		base.Disposition = NeedsInput
		base.Summary = fmt.Sprintf("Bind mount %s was not in the upload.", filepath.ToSlash(rel))
		base.Reason = fmt.Sprintf("Upload the file to mount it at %s.", vol.Target)
		return spec.File{}, base, false
	}
	if info.IsDir() {
		base.Disposition = Unsupported
		base.Summary = fmt.Sprintf("Directory %s is not copied.", filepath.ToSlash(rel))
		base.Reason = "Only a single config file can be mounted."
		return spec.File{}, base, false
	}
	if info.Size() > maxConfigFile {
		base.Disposition = Unsupported
		base.Summary = fmt.Sprintf("%s is larger than 1 MiB and is not copied.", filepath.ToSlash(rel))
		return spec.File{}, base, false
	}
	content, err := os.ReadFile(vol.Source)
	if err != nil {
		base.Disposition = NeedsInput
		base.Summary = fmt.Sprintf("Bind mount %s could not be read.", filepath.ToSlash(rel))
		return spec.File{}, base, false
	}
	if strings.ContainsRune(string(content), 0) {
		base.Disposition = Unsupported
		base.Summary = fmt.Sprintf("%s is not a text file and is not copied.", filepath.ToSlash(rel))
		return spec.File{}, base, false
	}
	base.Disposition = Changed
	base.Summary = fmt.Sprintf("%s is mounted as a config file at %s.", filepath.ToSlash(rel), vol.Target)
	base.Reason = "minikloud manages the file. It is not a host path."
	return spec.File{Path: vol.Target, Content: string(content)}, base, true
}

func jobSchedule(job types.JobConfig, name string) (string, []Finding, bool) {
	if job.Triggers == nil || len(job.Triggers.Schedule) == 0 {
		return "", []Finding{{
			Service:     name,
			Field:       "schedule",
			Disposition: Unsupported,
			Summary:     "A one-off job is not imported.",
			Reason:      "minikloud runs a cron process when the job has a schedule, and does not run a job that only starts by hand.",
		}}, false
	}
	var findings []Finding
	schedules := job.Triggers.Schedule
	cron := schedules[0].Cron
	if !validSchedule(cron) {
		return "", append(findings, Finding{
			Service:     name,
			Field:       "schedule",
			Disposition: NeedsInput,
			Summary:     fmt.Sprintf("Schedule %q is not a five-field cron expression.", cron),
		}), false
	}
	if len(schedules) > 1 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "schedule",
			Disposition: Changed,
			Summary:     "Only the first schedule is kept.",
			Reason:      fmt.Sprintf("%d schedules were set.", len(schedules)),
		})
	}
	tz := schedules[0].Timezone
	if tz != "" && !strings.EqualFold(tz, "UTC") && tz != "Etc/UTC" {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "schedule",
			Disposition: Changed,
			Summary:     fmt.Sprintf("Schedule %s is kept and interpreted in UTC.", cron),
			Reason:      fmt.Sprintf("Timezone %s is not copied.", tz),
		})
	} else {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "schedule",
			Disposition: Mapped,
			Summary:     "Schedule " + cron + ".",
		})
	}
	return cron, findings, true
}

func validSchedule(schedule string) bool {
	fields := strings.Fields(schedule)
	if len(fields) != 5 {
		return false
	}
	for _, f := range fields {
		for _, r := range f {
			if (r < '0' || r > '9') && r != '*' && r != '/' && r != '-' && r != ',' {
				return false
			}
		}
	}
	return true
}

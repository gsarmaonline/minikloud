package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

const (
	labelManaged = "app.kubernetes.io/managed-by"
	labelApp     = "minikloud.io/app"
	labelRole    = "minikloud.io/role"
	labelProcess = "minikloud.io/process"

	roleProcess = "process" // Deployments, CronJobs and their Services
	roleConfig  = "config"  // ConfigMaps and Secrets of the processes
	roleData    = "data"    // attachments: never pruned
	roleBackup  = "backup"  // backup CronJobs: removed when the policy is

	dataVolume   = "5Gi"
	backupVolume = "5Gi"
)

type obj = map[string]any

// Workload is a process ready to apply.
type Workload struct {
	Name string
	// Deployment is true for a web or worker process, which is waited on.
	Deployment bool
	YAML       string
}

// Plan is everything to apply for one app, in the order it is applied.
type Plan struct {
	Namespace string
	// Base is the namespace, config, secrets and attachments.
	Base string
	// StatefulSets are the attachments to wait for.
	StatefulSets []string
	// Release is the release Job, or empty.
	Release string
	// Layers are the processes in dependency order: a process is applied
	// after the Deployments it depends on are ready.
	Layers [][]Workload
	// Keep lists, by kind, the names that must exist afterwards. Any other
	// object of that kind that minikloud made for this app is removed.
	Keep map[string][]string
}

// Render builds the plan for a prepared spec. It refuses a spec that is not
// ready to deploy.
func Render(s spec.Spec) (Plan, error) {
	return RenderWith(s, Options{})
}

// Options are the settings of the cluster an app is rendered for.
type Options struct {
	// TLS asks for a certificate for every domain, from the cluster's
	// letsencrypt issuer.
	TLS bool
	// Issuer is the ClusterIssuer certificates are requested from; empty means
	// the one the platform installs.
	Issuer string
	// Offsite copies every backup to a bucket. Nil keeps backups on the cluster.
	Offsite *Offsite
}

// rcloneImage uploads backups. The database images have no S3 client.
const rcloneImage = "rclone/rclone:1.68.2"

// offsiteSecret holds the bucket settings and keys of an app's backup jobs.
const offsiteSecret = "minikloud-offsite"

// IssuerName is the cert-manager ClusterIssuer the platform installs.
const IssuerName = "letsencrypt"

// OptionsFor returns the TLS settings of a cluster. A k3s cluster gets
// certificates when it has a contact email, from the issuer minikloud
// installs; a kubeconfig cluster, when it names an issuer of its own.
func OptionsFor(c store.Cluster) Options {
	if c.Kind == store.KindKubeconfig {
		return Options{TLS: c.Issuer != "", Issuer: c.Issuer}
	}
	return Options{TLS: c.ACMEEmail != ""}
}

// RenderWith is Render for a cluster with its own settings.
func RenderWith(s spec.Spec, opts Options) (Plan, error) {
	if err := s.Ready(); err != nil {
		return Plan{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if len(s.Name) > maxName {
		return Plan{}, invalid("name %q is longer than %d characters", s.Name, maxName)
	}
	for _, name := range sortedKeys(s.Secrets) {
		if s.Secrets[name] == "" {
			return Plan{}, invalid("secret %s has no value", name)
		}
	}
	for _, svcName := range sortedKeys(s.Services) {
		for _, name := range sortedKeys(s.Services[svcName].Secrets) {
			if s.Services[svcName].Secrets[name] == "" {
				return Plan{}, invalid("secret %s of service %s has no value", name, svcName)
			}
		}
	}
	for _, name := range sortedKeys(s.Services) {
		if svc := s.Services[name]; svc.Health != nil && svc.Health.Path != "" && svc.Port == 0 {
			return Plan{}, invalid("service %s has an HTTP health check and no port", name)
		}
	}
	for _, name := range sortedKeys(s.Attachments) {
		a := s.Attachments[name]
		if (a.Engine == spec.EnginePostgres || a.Engine == spec.EngineS3) && a.Password == "" {
			return Plan{}, invalid("attachment %s has no password: prepare the spec first", name)
		}
	}

	r := &renderer{s: s, ns: Namespace(s.Name), keep: map[string][]string{}, tls: opts.TLS, issuer: opts.Issuer, offsite: opts.Offsite}
	var base []obj
	base = append(base, obj{
		"apiVersion": "v1", "kind": "Namespace",
		"metadata": obj{"name": r.ns, "labels": r.labels(roleConfig, nil)},
	})

	// Attachments come first: the app's variables name them.
	attachEnv := obj{}
	var statefulSets []string
	for _, name := range sortedKeys(s.Attachments) {
		a := s.Attachments[name]
		objs, vars := r.attachment(name, a)
		base = append(base, objs...)
		for k, v := range vars {
			attachEnv[k] = v
		}
		statefulSets = append(statefulSets, name)
	}

	if r.offsite != nil && len(r.keep["cronjob-backup"]) > 0 {
		r.keep["secret-backup"] = []string{offsiteSecret}
		offsiteEnv, err := r.offsite.env()
		if err != nil {
			return Plan{}, err
		}
		base = append(base, obj{"apiVersion": "v1", "kind": "Secret",
			"metadata": r.meta(offsiteSecret, roleBackup, nil), "type": "Opaque", "stringData": offsiteEnv})
	}

	r.appConfig = len(s.Config) > 0
	if r.appConfig {
		base = append(base, r.configMap("app-config", s.Config))
	}
	appSecret := obj{}
	for k, v := range attachEnv {
		appSecret[k] = v
	}
	for k, v := range s.Secrets {
		appSecret[k] = v
	}
	r.appSecret = len(appSecret) > 0
	if r.appSecret {
		base = append(base, r.secret("app-env", stringMap(appSecret)))
	}

	layers, err := layerOrder(s.Services)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{Namespace: r.ns, StatefulSets: statefulSets}

	var bundle []Workload
	for _, layer := range layers {
		var out []Workload
		for _, name := range layer {
			svc := s.Services[name]
			objs := r.process(name, svc, appSecret)
			// The ConfigMaps and Secrets of a process go in the base so they
			// exist before any process starts.
			base = append(base, objs.config...)
			text, err := encode(objs.workload, objs.service, objs.ingress)
			if err != nil {
				return Plan{}, err
			}
			w := Workload{Name: name, Deployment: svc.Kind() != spec.KindCron, YAML: text}
			out = append(out, w)
			bundle = append(bundle, w)
		}
		plan.Layers = append(plan.Layers, out)
	}

	if len(s.Release) > 0 {
		rel, err := r.release(layers, appSecret)
		if err != nil {
			return Plan{}, err
		}
		text, err := encode(rel)
		if err != nil {
			return Plan{}, err
		}
		plan.Release = text
	}

	text, err := encode(base...)
	if err != nil {
		return Plan{}, err
	}
	plan.Base = text
	for _, k := range []string{"deployment", "cronjob", "service", "ingress", "configmap", "secret"} {
		sort.Strings(r.keep[k])
	}
	plan.Keep = r.keep
	return plan, nil
}

type renderer struct {
	s         spec.Spec
	ns        string
	keep      map[string][]string
	appConfig bool
	appSecret bool
	tls       bool
	issuer    string
	offsite   *Offsite
}

func (r *renderer) labels(role string, extra map[string]string) obj {
	l := obj{labelManaged: "minikloud", labelApp: r.s.Name, labelRole: role}
	for k, v := range extra {
		l[k] = v
	}
	return l
}

func (r *renderer) meta(name, role string, extra map[string]string) obj {
	return obj{"name": name, "namespace": r.ns, "labels": r.labels(role, extra)}
}

func (r *renderer) configMap(name string, data map[string]string) obj {
	r.keep["configmap"] = append(r.keep["configmap"], name)
	return obj{"apiVersion": "v1", "kind": "ConfigMap", "metadata": r.meta(name, roleConfig, nil), "data": data}
}

func (r *renderer) secret(name string, data map[string]string) obj {
	r.keep["secret"] = append(r.keep["secret"], name)
	return obj{"apiVersion": "v1", "kind": "Secret", "metadata": r.meta(name, roleConfig, nil),
		"type": "Opaque", "stringData": data}
}

func stringMap(o obj) map[string]string {
	out := make(map[string]string, len(o))
	for k, v := range o {
		out[k] = v.(string)
	}
	return out
}

// attachment returns the objects of a data service and the variables the app
// receives to reach it.
func (r *renderer) attachment(name string, a spec.Attachment) ([]obj, map[string]any) {
	labels := map[string]string{labelProcess: name}
	port := a.Engine.Port()
	prefix := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	vars := map[string]any{
		prefix + "_HOST": name,
		prefix + "_PORT": strconv.Itoa(port),
	}

	creds := map[string]string{}
	container := obj{
		"name":  "data",
		"image": string(a.Engine) + ":" + a.Version,
		"ports": []obj{{"containerPort": port}},
	}
	var mount string
	var sidecars []obj
	var podSecurity obj
	switch a.Engine {
	case spec.EnginePostgres:
		creds["POSTGRES_USER"] = a.Username
		creds["POSTGRES_PASSWORD"] = a.Password
		creds["POSTGRES_DB"] = a.Database
		u := url.URL{Scheme: "postgres", User: url.UserPassword(a.Username, a.Password),
			Host: name + ":" + strconv.Itoa(port), Path: "/" + a.Database}
		vars[prefix+"_URL"] = u.String()
		vars[prefix+"_USER"] = a.Username
		vars[prefix+"_PASSWORD"] = a.Password
		vars[prefix+"_NAME"] = a.Database
		container["envFrom"] = []obj{{"secretRef": obj{"name": name + "-credentials"}}}
		container["env"] = []obj{{"name": "PGDATA", "value": "/var/lib/postgresql/data/pgdata"}}
		container["readinessProbe"] = obj{
			"exec":             obj{"command": []string{"sh", "-c", `pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB"`}},
			"periodSeconds":    5,
			"failureThreshold": 12,
		}
		mount = "/var/lib/postgresql/data"
	case spec.EngineS3:
		creds["RUSTFS_ACCESS_KEY"] = a.Username
		creds["RUSTFS_SECRET_KEY"] = a.Password
		creds["RUSTFS_VOLUMES"] = "/data"
		container["image"] = "rustfs/rustfs:" + a.Version
		vars[prefix+"_ENDPOINT"] = "http://" + name + ":" + strconv.Itoa(port)
		vars[prefix+"_ACCESS_KEY"] = a.Username
		vars[prefix+"_SECRET_KEY"] = a.Password
		vars[prefix+"_BUCKET"] = a.Database
		container["envFrom"] = []obj{{"secretRef": obj{"name": name + "-credentials"}}}
		container["readinessProbe"] = obj{
			"httpGet":          obj{"path": "/health/ready", "port": port},
			"periodSeconds":    5,
			"failureThreshold": 12,
		}
		mount = "/data"
		// RustFS runs as user 10001, which must own the volume.
		podSecurity = obj{"fsGroup": 10001}
		// The server makes no bucket by itself. This container makes the
		// one the app was promised, once the server answers, and stays up
		// so the pod does.
		sidecars = append(sidecars, obj{
			"name":  "bucket",
			"image": rcloneImage,
			"env": []obj{
				{"name": "RCLONE_CONFIG_S3_TYPE", "value": "s3"},
				{"name": "RCLONE_CONFIG_S3_PROVIDER", "value": "Other"},
				{"name": "RCLONE_CONFIG_S3_ENDPOINT", "value": "http://localhost:" + strconv.Itoa(port)},
				{"name": "RCLONE_CONFIG_S3_ACCESS_KEY_ID", "valueFrom": obj{"secretKeyRef": obj{"name": name + "-credentials", "key": "RUSTFS_ACCESS_KEY"}}},
				{"name": "RCLONE_CONFIG_S3_SECRET_ACCESS_KEY", "valueFrom": obj{"secretKeyRef": obj{"name": name + "-credentials", "key": "RUSTFS_SECRET_KEY"}}},
				{"name": "BUCKET", "value": a.Database},
			},
			"command": []string{"sh", "-c", `until rclone mkdir "s3:$BUCKET" 2>/dev/null; do sleep 2; done; exec sleep 2147483647`},
		})
	default: // redis
		creds["REDIS_PASSWORD"] = a.Password
		host := name + ":" + strconv.Itoa(port)
		if a.Password == "" {
			vars[prefix+"_URL"] = "redis://" + host
		} else {
			vars[prefix+"_URL"] = (&url.URL{Scheme: "redis", User: url.UserPassword("", a.Password), Host: host}).String()
			vars[prefix+"_PASSWORD"] = a.Password
		}
		container["envFrom"] = []obj{{"secretRef": obj{"name": name + "-credentials"}}}
		container["command"] = []string{"sh", "-c", `exec redis-server --appendonly yes ${REDIS_PASSWORD:+--requirepass "$REDIS_PASSWORD"}`}
		container["readinessProbe"] = obj{
			"exec":             obj{"command": []string{"sh", "-c", `REDISCLI_AUTH="$REDIS_PASSWORD" redis-cli ping | grep -q PONG`}},
			"periodSeconds":    5,
			"failureThreshold": 12,
		}
		mount = "/data"
	}
	container["volumeMounts"] = []obj{{"name": "data", "mountPath": mount}}

	secret := obj{"apiVersion": "v1", "kind": "Secret", "metadata": r.meta(name+"-credentials", roleData, nil),
		"type": "Opaque", "stringData": creds}
	service := obj{"apiVersion": "v1", "kind": "Service", "metadata": r.meta(name, roleData, nil),
		"spec": obj{
			"selector": obj{labelProcess: name},
			"ports":    []obj{{"name": "data", "port": port, "targetPort": port}},
		}}
	podSpec := obj{"containers": append([]obj{container}, sidecars...), "enableServiceLinks": false}
	if podSecurity != nil {
		podSpec["securityContext"] = podSecurity
	}
	set := obj{"apiVersion": "apps/v1", "kind": "StatefulSet", "metadata": r.meta(name, roleData, labels),
		"spec": obj{
			"serviceName": name,
			"replicas":    1,
			"selector":    obj{"matchLabels": obj{labelProcess: name}},
			"template": obj{
				"metadata": obj{"labels": obj{labelProcess: name, labelApp: r.s.Name}},
				"spec":     podSpec,
			},
			"volumeClaimTemplates": []obj{{
				"metadata": obj{"name": "data"},
				"spec": obj{
					"accessModes": []string{"ReadWriteOnce"},
					"resources":   obj{"requests": obj{"storage": dataVolume}},
				},
			}},
		}}
	out := []obj{secret, service, set}
	if schedule, keep, on := a.BackupPolicy(); on {
		out = append(out, r.backupObjects(name, a, schedule, keep)...)
	}
	return out, vars
}

// backupObjects is the volume that holds the backups of an attachment and
// the CronJob that writes them. The volume is not pruned with the CronJob:
// turning the schedule off keeps the backups already taken.
func (r *renderer) backupObjects(name string, a spec.Attachment, schedule string, keep int) []obj {
	file := fmt.Sprintf("/backups/%s-$ts", name)
	var image, script string
	switch a.Engine {
	case spec.EnginePostgres:
		image = "postgres:" + a.Version
		script = fmt.Sprintf(`set -eu
ts=$(date -u +%%Y%%m%%dT%%H%%M%%SZ)
f=%[1]s.dump
PGPASSWORD="$POSTGRES_PASSWORD" pg_dump -Fc -h %[2]s -U "$POSTGRES_USER" -d "$POSTGRES_DB" -f "$f.partial"
mv "$f.partial" "$f"
echo "Backed up to $f ($(wc -c < "$f") bytes)"
ls -1t /backups/%[2]s-*.dump | tail -n +%[3]d | xargs -r rm -f
`, file, name, keep+1)
	default: // redis
		image = "redis:" + a.Version
		script = fmt.Sprintf(`set -eu
ts=$(date -u +%%Y%%m%%dT%%H%%M%%SZ)
f=%[1]s.rdb
if [ -n "${REDIS_PASSWORD:-}" ]; then export REDISCLI_AUTH="$REDIS_PASSWORD"; fi
redis-cli -h %[2]s --rdb "$f.partial"
mv "$f.partial" "$f"
echo "Backed up to $f ($(wc -c < "$f") bytes)"
ls -1t /backups/%[2]s-*.rdb | tail -n +%[3]d | xargs -r rm -f
`, file, name, keep+1)
	}
	job := name + "-backup"
	dump := obj{
		"name":         "backup",
		"image":        image,
		"command":      []string{"sh", "-c", script},
		"envFrom":      []obj{{"secretRef": obj{"name": name + "-credentials"}}},
		"volumeMounts": []obj{{"name": "backups", "mountPath": "/backups"}},
	}
	containers := []obj{dump}
	var initContainers []obj
	if r.offsite != nil {
		// The dump runs first. The container that follows copies it to the
		// bucket and keeps the same number of backups there as on the volume.
		dump["name"] = "dump"
		initContainers = []obj{dump}
		containers = []obj{{
			"name":         "offsite",
			"image":        rcloneImage,
			"command":      []string{"sh", "-c", uploadScript(r.offsite.path(r.s.Name, name), name, backupExt(a.Engine), keep)},
			"envFrom":      []obj{{"secretRef": obj{"name": offsiteSecret}}},
			"volumeMounts": []obj{{"name": "backups", "mountPath": "/backups", "readOnly": true}},
		}}
	}
	r.keep["cronjob-backup"] = append(r.keep["cronjob-backup"], job)
	claim := obj{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": r.meta(name+"-backups", roleData, nil),
		"spec": obj{
			"accessModes": []string{"ReadWriteOnce"},
			"resources":   obj{"requests": obj{"storage": backupVolume}},
		}}
	pod := obj{
		"restartPolicy":      "Never",
		"enableServiceLinks": false,
		// Volumes are tied to the node they were created on. Running
		// next to the database creates the backup volume on the
		// database's node, so a restore can mount both.
		"affinity": obj{"podAffinity": obj{"requiredDuringSchedulingIgnoredDuringExecution": []obj{{
			"topologyKey":   "kubernetes.io/hostname",
			"labelSelector": obj{"matchLabels": obj{labelApp: r.s.Name, labelProcess: name}},
		}}}},
		"containers": containers,
		"volumes":    []obj{{"name": "backups", "persistentVolumeClaim": obj{"claimName": name + "-backups"}}},
	}
	if len(initContainers) > 0 {
		pod["initContainers"] = initContainers
	}
	cron := obj{"apiVersion": "batch/v1", "kind": "CronJob", "metadata": r.meta(job, roleBackup, nil),
		"spec": obj{
			"schedule": schedule,
			// A CronJob runs in the time zone of the cluster's control plane
			// unless told otherwise. The schedule is documented as UTC.
			"timeZone":                   "Etc/UTC",
			"concurrencyPolicy":          "Forbid",
			"successfulJobsHistoryLimit": 1,
			"failedJobsHistoryLimit":     3,
			"jobTemplate": obj{"spec": obj{
				"backoffLimit":          1,
				"activeDeadlineSeconds": 3600,
				"template": obj{
					"metadata": obj{"labels": obj{labelApp: r.s.Name, labelProcess: job}},
					"spec":     pod,
				},
			}},
		}}
	return []obj{claim, cron}
}

type processObjects struct {
	config   []obj
	workload obj
	service  obj
	ingress  obj
}

// process builds the objects of one service.
func (r *renderer) process(name string, svc spec.Service, appSecret obj) processObjects {
	var out processObjects
	var envFrom []obj
	hash := sha256.New()
	add := func(parts ...string) {
		for _, p := range parts {
			hash.Write([]byte(p))
			hash.Write([]byte{0})
		}
	}
	addMap := func(m map[string]string) {
		for _, k := range sortedKeys(m) {
			add(k, m[k])
		}
	}

	if r.appConfig {
		envFrom = append(envFrom, obj{"configMapRef": obj{"name": "app-config"}})
		addMap(r.s.Config)
	}
	if r.appSecret {
		envFrom = append(envFrom, obj{"secretRef": obj{"name": "app-env"}})
		addMap(stringMap(appSecret))
	}
	if len(svc.Config) > 0 {
		out.config = append(out.config, r.configMap(name+"-config", svc.Config))
		envFrom = append(envFrom, obj{"configMapRef": obj{"name": name + "-config"}})
		addMap(svc.Config)
	}
	if len(svc.Secrets) > 0 {
		out.config = append(out.config, r.secret(name+"-env", svc.Secrets))
		envFrom = append(envFrom, obj{"secretRef": obj{"name": name + "-env"}})
		addMap(svc.Secrets)
	}

	var volumes, mounts []obj
	if len(svc.Files) > 0 {
		files := map[string]string{}
		for i, f := range svc.Files {
			key := "f" + strconv.Itoa(i)
			files[key] = f.Content
			mounts = append(mounts, obj{"name": "files", "mountPath": f.Path, "subPath": key, "readOnly": true})
			add(f.Path, f.Content)
		}
		out.config = append(out.config, r.configMap(name+"-files", files))
		volumes = append(volumes, obj{"name": "files", "configMap": obj{"name": name + "-files"}})
	}

	preset, _ := svc.Size.Preset()
	container := obj{
		"name":  "app",
		"image": svc.Image,
		// Requests are half of the preset, so a node can hold more processes
		// than the limits alone would allow.
		"resources": obj{
			"limits":   obj{"cpu": fmt.Sprintf("%dm", preset.MilliCPU), "memory": fmt.Sprintf("%dMi", preset.Memory>>20)},
			"requests": obj{"cpu": fmt.Sprintf("%dm", preset.MilliCPU/2), "memory": fmt.Sprintf("%dMi", preset.Memory>>20/2)},
		},
	}
	if len(svc.Entrypoint) > 0 {
		container["command"] = svc.Entrypoint
	}
	if len(svc.Command) > 0 {
		container["args"] = svc.Command
	}
	if len(envFrom) > 0 {
		container["envFrom"] = envFrom
	}
	if len(mounts) > 0 {
		container["volumeMounts"] = mounts
	}
	ports := servicePorts(svc)
	if len(ports) > 0 {
		var cp []obj
		for _, p := range ports {
			cp = append(cp, obj{"containerPort": p})
		}
		container["ports"] = cp
	}
	if h := svc.Health; h != nil {
		probe := obj{"periodSeconds": 10, "failureThreshold": 6}
		if h.Path != "" {
			probe["httpGet"] = obj{"path": h.Path, "port": svc.Port}
		} else {
			probe["exec"] = obj{"command": h.Command}
		}
		container["readinessProbe"] = probe
	}
	sum := hex.EncodeToString(hash.Sum(nil))[:16]

	// Service links add DB_PORT=tcp://... style variables for every Service in
	// the namespace, which clash with the connection variables minikloud sets.
	podSpec := obj{"containers": []obj{container}, "enableServiceLinks": false}
	if len(volumes) > 0 {
		podSpec["volumes"] = volumes
	}
	selector := map[string]string{labelProcess: name}

	if svc.Kind() == spec.KindCron {
		podSpec["restartPolicy"] = "OnFailure"
		r.keep["cronjob"] = append(r.keep["cronjob"], name)
		out.workload = obj{"apiVersion": "batch/v1", "kind": "CronJob", "metadata": r.meta(name, roleProcess, selector),
			"spec": obj{
				"schedule":                   svc.Schedule,
				"concurrencyPolicy":          "Forbid",
				"successfulJobsHistoryLimit": 1,
				"failedJobsHistoryLimit":     1,
				"jobTemplate": obj{"spec": obj{
					"backoffLimit": 2,
					"template": obj{
						"metadata": obj{"labels": obj{labelProcess: name, labelApp: r.s.Name},
							"annotations": obj{"minikloud.io/config": sum}},
						"spec": podSpec,
					},
				}},
			}}
		return out
	}

	r.keep["deployment"] = append(r.keep["deployment"], name)
	out.workload = obj{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": r.meta(name, roleProcess, selector),
		"spec": obj{
			"replicas": svc.Replicas,
			"selector": obj{"matchLabels": obj{labelProcess: name}},
			"template": obj{
				// The config hash changes the pod template, so a changed
				// variable or file rolls the pods.
				"metadata": obj{"labels": obj{labelProcess: name, labelApp: r.s.Name},
					"annotations": obj{"minikloud.io/config": sum}},
				"spec": podSpec,
			},
		}}
	if len(ports) > 0 {
		var sp []obj
		for _, p := range ports {
			sp = append(sp, obj{"name": "p" + strconv.Itoa(p), "port": p, "targetPort": p})
		}
		r.keep["service"] = append(r.keep["service"], name)
		if len(svc.Domains) > 0 {
			out.ingress = r.ingress(name, svc)
		}
		out.service = obj{"apiVersion": "v1", "kind": "Service", "metadata": r.meta(name, roleProcess, selector),
			"spec": obj{"selector": obj{labelProcess: name}, "ports": sp}}
	}
	return out
}

// ingress routes the domains of a web process to its Service, through the
// cluster's default ingress controller (Traefik in k3s).
func (r *renderer) ingress(name string, svc spec.Service) obj {
	r.keep["ingress"] = append(r.keep["ingress"], name)
	var rules []obj
	for _, d := range svc.Domains {
		rules = append(rules, obj{"host": d, "http": obj{"paths": []obj{{
			"path": "/", "pathType": "Prefix",
			"backend": obj{"service": obj{"name": name, "port": obj{"number": svc.Port}}},
		}}}})
	}
	meta := r.meta(name, roleProcess, map[string]string{labelProcess: name})
	spec0 := obj{"rules": rules}
	if r.tls {
		issuer := r.issuer
		if issuer == "" {
			issuer = IssuerName
		}
		meta["annotations"] = obj{"cert-manager.io/cluster-issuer": issuer}
		spec0["tls"] = []obj{{"hosts": svc.Domains, "secretName": name + "-tls"}}
	}
	return obj{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "metadata": meta, "spec": spec0}
}

func servicePorts(svc spec.Service) []int {
	var ports []int
	if svc.Port != 0 {
		ports = append(ports, svc.Port)
	}
	ports = append(ports, svc.Expose...)
	return ports
}

// release builds the release Job. It runs the release command in the image
// and with the variables of the first process: a web process if there is
// one, otherwise the first by name.
func (r *renderer) release(layers [][]string, appSecret obj) (obj, error) {
	var names []string
	for _, l := range layers {
		names = append(names, l...)
	}
	sort.Strings(names)
	pick := ""
	for _, n := range names {
		svc := r.s.Services[n]
		if svc.Kind() == spec.KindWeb {
			pick = n
			break
		}
	}
	if pick == "" {
		for _, n := range names {
			if r.s.Services[n].Kind() != spec.KindCron {
				pick = n
				break
			}
		}
	}
	if pick == "" {
		pick = names[0]
	}
	// The process objects are built only for their container; the ConfigMaps
	// and Secrets they name already exist from the process itself.
	scratch := &renderer{s: r.s, ns: r.ns, keep: map[string][]string{}, appConfig: r.appConfig, appSecret: r.appSecret}
	po := scratch.process(pick, r.s.Services[pick], appSecret)
	podSpec := podSpecOf(po.workload)
	container := podSpec["containers"].([]obj)[0]
	container["name"] = "release"
	container["command"] = r.s.Release
	delete(container, "args")
	delete(container, "ports")
	delete(container, "readinessProbe")
	podSpec["restartPolicy"] = "Never"
	return obj{"apiVersion": "batch/v1", "kind": "Job", "metadata": r.meta("release", roleProcess, nil),
		"spec": obj{
			"backoffLimit":            0,
			"ttlSecondsAfterFinished": 86400,
			"template": obj{
				"metadata": obj{"labels": obj{labelApp: r.s.Name, labelProcess: "release"}},
				"spec":     podSpec,
			},
		}}, nil
}

func podSpecOf(workload obj) obj {
	spec := workload["spec"].(obj)
	if jt, ok := spec["jobTemplate"]; ok {
		return jt.(obj)["spec"].(obj)["template"].(obj)["spec"].(obj)
	}
	return spec["template"].(obj)["spec"].(obj)
}

// layerOrder groups services so every service comes after the ones it
// depends on, with the names in each layer sorted.
func layerOrder(services map[string]spec.Service) ([][]string, error) {
	placed := map[string]bool{}
	var layers [][]string
	for len(placed) < len(services) {
		var layer []string
		for _, name := range sortedKeys(services) {
			if placed[name] {
				continue
			}
			ready := true
			for _, dep := range services[name].DependsOn {
				if !placed[dep] {
					ready = false
					break
				}
			}
			if ready {
				layer = append(layer, name)
			}
		}
		if len(layer) == 0 {
			return nil, invalid("services depend on each other in a cycle")
		}
		for _, name := range layer {
			placed[name] = true
		}
		layers = append(layers, layer)
	}
	return layers, nil
}

// encode writes objects as one multi-document YAML. nil objects are skipped.
func encode(objs ...obj) (string, error) {
	var b strings.Builder
	n := 0
	for _, o := range objs {
		if o == nil {
			continue
		}
		data, err := yaml.Marshal(o)
		if err != nil {
			return "", err
		}
		if n > 0 {
			b.WriteString("---\n")
		}
		b.Write(data)
		n++
	}
	return b.String(), nil
}

func sortedKeys[M ~map[string]V, V any](m M) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// uploadScript copies the newest backup of an attachment to the bucket, then
// deletes the oldest ones there beyond keep.
func uploadScript(remote, attachment, ext string, keep int) string {
	return fmt.Sprintf(`set -eu
newest=$(ls -1t /backups/%[2]s-*%[3]s | head -n 1)
test -n "$newest"
rclone copyto "$newest" "%[1]s/$(basename "$newest")" --s3-no-check-bucket
echo "Copied $(basename "$newest") to %[1]s"
rclone lsf --files-only "%[1]s" | sort -r | tail -n +%[4]d | while read -r old; do
  echo "Removing the old offsite backup $old"
  rclone deletefile "%[1]s/$old"
done
`, remote, attachment, ext, keep+1)
}

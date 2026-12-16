package cloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"minikloud/internal/store"
	"minikloud/internal/tfstate"
)

// Drivers servers are managed with.
const (
	DriverNative    = "native"
	DriverTerraform = "terraform"
)

// Terraform runs Terraform (or OpenTofu) for the clusters whose servers it
// manages. The state of each cluster lives in minikloud's own state store, the
// same one Terraform's http backend serves, so a person running terraform
// against it and minikloud share one state and one lock.
type Terraform struct {
	// Bin is the terraform or tofu executable.
	Bin string
	// Dir holds a working directory per cluster, and the plugin cache.
	Dir    string
	States *tfstate.Service
	// Env is added to the environment of every run; tests use it to point
	// providers at a double.
	Env []string
}

// FindTerraform returns the Terraform to use. setting is MINIKLOUD_TERRAFORM:
// empty looks for terraform, then tofu, on the PATH; "off" turns it off; any
// other value is the executable. It returns nil when there is none, and then
// every cluster is managed natively.
func FindTerraform(setting, dir string, states *tfstate.Service) *Terraform {
	var bin string
	switch setting {
	case "off":
		return nil
	case "":
		for _, name := range []string{"terraform", "tofu"} {
			if p, err := exec.LookPath(name); err == nil {
				bin = p
				break
			}
		}
	default:
		p, err := exec.LookPath(setting)
		if err != nil {
			return nil
		}
		bin = p
	}
	if bin == "" {
		return nil
	}
	return &Terraform{Bin: bin, Dir: dir, States: states}
}

// terraformProviders are the providers there is HCL for.
var terraformProviders = map[string]bool{Hetzner: true, AWS: true}

// adoptableProviders are those whose servers can be taken over by Terraform.
var adoptableProviders = map[string]bool{Hetzner: true}

// credentialEnv is how a provider's token reaches its Terraform provider,
// which keeps the token out of the files written to disk.
func credentialEnv(kind, token string) []string {
	switch kind {
	case Hetzner:
		env := []string{"HCLOUD_TOKEN=" + token}
		if api := os.Getenv("MINIKLOUD_HETZNER_API"); api != "" {
			env = append(env, "HCLOUD_ENDPOINT="+api)
		}
		return env
	case AWS:
		id, secret, _ := strings.Cut(token, ":")
		env := []string{"AWS_ACCESS_KEY_ID=" + id, "AWS_SECRET_ACCESS_KEY=" + secret, "AWS_EC2_METADATA_DISABLED=true"}
		if ep := os.Getenv("MINIKLOUD_AWS_ENDPOINT"); ep != "" {
			env = append(env, "AWS_ENDPOINT_URL="+ep)
		}
		return env
	}
	return nil
}

var stateNameRe = regexp.MustCompile(`[^a-z0-9]+`)

// StateName is the name of the state that holds a cluster's servers.
func StateName(cluster string) string {
	n := strings.Trim(stateNameRe.ReplaceAllString(strings.ToLower(cluster), "-"), "-")
	if len(n) > 30 {
		n = strings.Trim(n[:30], "-")
	}
	return "cluster-" + n
}

// tfDriver makes a cluster's servers with Terraform.
type tfDriver struct {
	tf   *Terraform
	kind string
	env  []string
	may  guard
}

// Driver returns the driver that manages servers of a provider with Terraform.
// may is asked before any command that changes something at the provider.
func (t *Terraform) Driver(kind, token string, may guard) Driver {
	return &tfDriver{tf: t, kind: kind, env: credentialEnv(kind, token), may: may}
}

func (d *tfDriver) Apply(ctx context.Context, want Desired, log io.Writer) (Result, error) {
	if want.Cluster == "" {
		return Result{}, errors.New("Terraform manages the servers of a cluster")
	}
	name := StateName(want.Cluster)
	svc := d.tf.States
	if _, _, err := svc.Create(ctx, name); err != nil && !errors.Is(err, store.ErrConflict) {
		return Result{}, err
	}

	// The lock is the one Terraform's own runs take, so minikloud and a person
	// at a terminal never apply to the same state at once.
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	lock := hex.EncodeToString(id)
	info, _ := json.Marshal(map[string]string{"ID": lock, "Operation": "OperationTypeApply", "Who": "minikloud",
		"Version": "minikloud", "Created": time.Now().UTC().Format(time.RFC3339)})
	if held, err := svc.Lock(ctx, name, info); err != nil {
		if errors.Is(err, store.ErrLocked) {
			return Result{}, fmt.Errorf("the Terraform state %s is locked by %s: wait for that run to end, or unlock it", name, who(held.LockInfo))
		}
		return Result{}, err
	}
	defer func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := svc.Unlock(bg, name, info); err != nil {
			fmt.Fprintf(log, "Could not release the lock of state %s: %v\n", name, err)
		}
	}()

	run := &tfRun{tf: d.tf, dir: d.tf.workDir(name), name: name, lock: lock, env: d.env, may: d.may, log: log, kind: d.kind, region: regionOf(d.kind, want)}
	if err := run.prepare(ctx); err != nil {
		return Result{}, err
	}
	known, err := run.machines()
	if err != nil {
		return Result{}, err
	}
	// Servers minikloud has that this state does not: someone made them
	// another way. Terraform would plan to create them again.
	for _, m := range want.Servers {
		if m.ID != "" && !known.has(m.ID) && want.Import == nil {
			return Result{}, fmt.Errorf("server %s is not in the Terraform state %s, so Terraform cannot manage it", m.Name, name)
		}
	}

	hcl, err := d.hcl(want)
	if err != nil {
		return Result{}, err
	}
	applyErr := run.apply(ctx, hcl)
	// Whatever Terraform made is in the state, even when it failed halfway: keep it.
	if err := run.push(ctx); err != nil && applyErr == nil {
		applyErr = err
	}
	after, err := run.machines()
	if err != nil {
		return Result{}, errors.Join(applyErr, err)
	}

	// What Terraform made is announced to the caller, which records it. One it
	// cannot record is destroyed again, as the native driver deletes it.
	var res Result
	var drop []string
	for _, m := range want.Servers {
		got, ok := after.byName[m.Name]
		if !ok {
			continue
		}
		m.ID, m.IP = got.ID, got.IP
		if !known.has(got.ID) && d.announce(ctx, want, &m, log, &applyErr) != nil {
			drop = append(drop, m.Name)
			continue
		}
		res.Servers = append(res.Servers, m)
	}
	if len(drop) > 0 {
		keep := want
		keep.Servers = nil
		for _, m := range want.Servers {
			if !contains(drop, m.Name) {
				keep.Servers = append(keep.Servers, m)
			}
		}
		if hcl, err := d.hcl(keep); err == nil {
			if err := run.apply(ctx, hcl); err != nil {
				fmt.Fprintf(log, "Could not destroy %s again: %v. Delete it at the provider.\n", strings.Join(drop, ", "), err)
			}
			_ = run.push(ctx)
		}
	}
	// A server removed from Desired that Terraform still holds was not
	// destroyed: report it as there.
	for _, m := range want.Remove {
		if _, ok := after.byName[m.Name]; ok && applyErr != nil {
			res.Servers = append(res.Servers, m)
		}
	}
	if applyErr != nil {
		return res, fmt.Errorf("terraform: %w", applyErr)
	}
	return res, nil
}

func (d *tfDriver) announce(ctx context.Context, want Desired, m *Machine, log io.Writer, applyErr *error) error {
	if want.Created == nil {
		return nil
	}
	fmt.Fprintf(log, "%s is running at %s\n", m.Name, m.IP)
	if err := want.Created(ctx, *m); err != nil {
		*applyErr = errors.Join(*applyErr, err)
		return err
	}
	return nil
}

func (d *tfDriver) hcl(want Desired) (string, error) { return hclFor(d.kind, want) }

// hclFor is the Terraform for a cluster's servers at a provider: what minikloud
// runs, and what it hands to someone who wants to run it themselves.
func hclFor(kind string, want Desired) (string, error) {
	switch kind {
	case Hetzner:
		return hetznerHCL(want), nil
	case AWS:
		return awsHCL(want)
	}
	return "", fmt.Errorf("there is no Terraform for provider %q", kind)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// who reads the holder of a lock out of the information Terraform sent.
func who(info string) string {
	var li struct{ Who, Operation string }
	if json.Unmarshal([]byte(info), &li) != nil || li.Who == "" {
		return "someone"
	}
	return li.Who + " (" + strings.TrimPrefix(li.Operation, "OperationType") + ")"
}

// tfRun is one run of Terraform in a working directory.
type tfRun struct {
	tf   *Terraform
	dir  string
	name string
	lock string
	env  []string
	// may is asked before a command that changes something at the provider.
	may guard
	log io.Writer
	// kind is the provider, which says what the servers in the state are
	// called; region is where AWS servers are, for their ids.
	kind, region string
}

func (r *tfRun) statePath() string { return filepath.Join(r.dir, "terraform.tfstate") }

// pull puts the state from minikloud's store in the working directory.
func (r *tfRun) pull(ctx context.Context) error {
	state, err := r.tf.States.Read(ctx, r.name)
	if err != nil {
		return err
	}
	if state == nil {
		for _, f := range []string{"terraform.tfstate", "terraform.tfstate.backup"} {
			_ = os.Remove(filepath.Join(r.dir, f))
		}
		return nil
	}
	return os.WriteFile(r.statePath(), state, 0o600)
}

// push writes the working directory's state back, when it changed.
func (r *tfRun) push(ctx context.Context) error {
	local, err := os.ReadFile(r.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if stored, err := r.tf.States.Read(ctx, r.name); err == nil && bytes.Equal(stored, local) {
		return nil
	}
	_, err = r.tf.States.Write(ctx, r.name, r.lock, local)
	return err
}

func (r *tfRun) command(ctx context.Context, out io.Writer, args ...string) error {
	if err := r.allowed(ctx, args); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, r.tf.Bin, args...)
	cmd.Dir = r.dir
	plugins := filepath.Join(r.tf.Dir, "plugins")
	_ = os.MkdirAll(plugins, 0o700)
	cmd.Env = append(append(append(os.Environ(), "TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1", "TF_PLUGIN_CACHE_DIR="+plugins), r.tf.Env...), r.env...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", filepath.Base(r.tf.Bin), args[0], err)
	}
	return nil
}

func (r *tfRun) write(hcl string) error {
	return os.WriteFile(filepath.Join(r.dir, "main.tf"), []byte(hcl), 0o600)
}

func (r *tfRun) apply(ctx context.Context, hcl string) error {
	if err := r.write(hcl); err != nil {
		return err
	}
	fmt.Fprintf(r.log, "==> Terraform: init\n")
	if err := r.command(ctx, r.log, "init", "-no-color", "-input=false"); err != nil {
		return err
	}
	fmt.Fprintf(r.log, "==> Terraform: apply\n")
	return r.command(ctx, r.log, "apply", "-no-color", "-input=false", "-auto-approve")
}

// workDir is where the files of a state are kept.
func (t *Terraform) workDir(name string) string { return filepath.Join(t.Dir, name) }

// prepare makes the working directory and puts the stored state in it.
func (r *tfRun) prepare(ctx context.Context) error {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return err
	}
	return r.pull(ctx)
}

// tfServers are the servers in a state.
type tfServers struct {
	byName map[string]Machine
	ids    map[string]bool
}

func (s tfServers) has(id string) bool { return s.ids[id] }

// machines reads the servers out of the working directory's state.
func (r *tfRun) machines() (tfServers, error) {
	out := tfServers{byName: map[string]Machine{}, ids: map[string]bool{}}
	raw, err := os.ReadFile(r.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	var st struct {
		Resources []struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Instances []struct {
				IndexKey   string     `json:"index_key"`
				Attributes stateAttrs `json:"attributes"`
			} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return out, fmt.Errorf("the state is not readable: %w", err)
	}
	typ, ipOf := "hcloud_server", func(a stateAttrs) string { return a.IPv4 }
	if r.kind == AWS {
		typ, ipOf = "aws_instance", func(a stateAttrs) string { return a.PublicIP }
	}
	for _, res := range st.Resources {
		if res.Type != typ || res.Name != "node" {
			continue
		}
		for _, in := range res.Instances {
			id := strings.Trim(string(in.Attributes.ID), `"`)
			if r.kind == AWS {
				id = r.region + "/" + id // the id minikloud keeps
			}
			out.byName[in.IndexKey] = Machine{Name: in.IndexKey, ID: id, IP: ipOf(in.Attributes)}
			out.ids[id] = true
		}
	}
	return out, nil
}

var planCountsRe = regexp.MustCompile(`Plan: (\d+) to import, (\d+) to add, (\d+) to change, (\d+) to destroy`)

// Adopt takes over servers and a firewall that exist, which Terraform did not
// make, into the cluster's state. It plans first, and goes on only if the plan
// destroys and replaces nothing: taking over must not change what runs.
func (d *tfDriver) Adopt(ctx context.Context, want Desired, log io.Writer) error {
	if want.Import == nil || want.Cluster == "" {
		return errors.New("nothing to take over")
	}
	name := StateName(want.Cluster)
	svc := d.tf.States
	if _, _, err := svc.Create(ctx, name); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	lock := hex.EncodeToString(id)
	info, _ := json.Marshal(map[string]string{"ID": lock, "Operation": "OperationTypeApply", "Who": "minikloud (taking over servers)",
		"Version": "minikloud", "Created": time.Now().UTC().Format(time.RFC3339)})
	if held, err := svc.Lock(ctx, name, info); err != nil {
		if errors.Is(err, store.ErrLocked) {
			return fmt.Errorf("the Terraform state %s is locked by %s", name, who(held.LockInfo))
		}
		return err
	}
	defer func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = svc.Unlock(bg, name, info)
	}()

	run := &tfRun{tf: d.tf, dir: d.tf.workDir(name), name: name, lock: lock, env: d.env, may: d.may, log: log}
	if err := run.prepare(ctx); err != nil {
		return err
	}
	if have, err := run.machines(); err != nil {
		return err
	} else if len(have.byName) > 0 {
		return fmt.Errorf("the Terraform state %s holds servers already", name)
	}
	hcl, err := d.hcl(want)
	if err != nil {
		return err
	}
	if err := run.write(hcl); err != nil {
		return err
	}
	fmt.Fprintf(log, "==> Terraform: init\n")
	if err := run.command(ctx, log, "init", "-no-color", "-input=false"); err != nil {
		return err
	}
	fmt.Fprintf(log, "==> Terraform: plan\n")
	var out bytes.Buffer
	if err := run.command(ctx, io.MultiWriter(log, &out), "plan", "-no-color", "-input=false", "-out=adopt.tfplan"); err != nil {
		return err
	}
	if m := planCountsRe.FindStringSubmatch(out.String()); m != nil && m[4] != "0" {
		return fmt.Errorf("taking over would destroy %s resource(s); nothing was changed", m[4])
	}
	if strings.Contains(out.String(), "must be replaced") {
		return errors.New("taking over would replace a resource; nothing was changed")
	}
	// A server may differ from the configuration only in what is a default
	// that the provider fills in; anything else would change a server that runs.
	if err := run.checkServersUntouched(ctx, "adopt.tfplan"); err != nil {
		return err
	}
	fmt.Fprintf(log, "==> Terraform: apply\n")
	applyErr := run.command(ctx, log, "apply", "-no-color", "-input=false", "adopt.tfplan")
	if err := run.push(ctx); err != nil && applyErr == nil {
		applyErr = err
	}
	return applyErr
}

// harmless are the attributes of a server that an import leaves empty and the
// provider then sets to their defaults, which changes nothing at the provider.
var harmless = map[string]bool{
	"keep_disk": true, "shutdown_before_deletion": true, "backups": true, "delete_protection": true,
	"rebuild_protection": true, "allow_deprecated_images": true, "ignore_remote_firewall_ids": true,
}

// checkServersUntouched reads a saved plan and refuses it if it would change a
// server in a way that is not a default being filled in.
func (r *tfRun) checkServersUntouched(ctx context.Context, plan string) error {
	var out bytes.Buffer
	if err := r.command(ctx, &out, "show", "-json", plan); err != nil {
		return err
	}
	var p struct {
		ResourceChanges []struct {
			Address string `json:"address"`
			Type    string `json:"type"`
			Change  struct {
				Actions []string       `json:"actions"`
				Before  map[string]any `json:"before"`
				After   map[string]any `json:"after"`
			} `json:"change"`
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal(out.Bytes(), &p); err != nil {
		return fmt.Errorf("the plan is not readable: %w", err)
	}
	for _, rc := range p.ResourceChanges {
		if rc.Type != "hcloud_server" && rc.Type != "aws_instance" {
			continue
		}
		for _, a := range rc.Change.Actions {
			if a != "update" {
				continue
			}
			var keys []string
			for k, v := range rc.Change.After {
				if b, ok := rc.Change.Before[k]; !ok || fmt.Sprint(b) != fmt.Sprint(v) {
					if !harmless[k] {
						keys = append(keys, k)
					}
				}
			}
			if len(keys) > 0 {
				sort.Strings(keys)
				return fmt.Errorf("taking over would change %s (%s); nothing was changed", rc.Address, strings.Join(keys, ", "))
			}
		}
	}
	return nil
}

// stateAttrs are the attributes of a server in a state that minikloud reads.
type stateAttrs struct {
	ID       json.RawMessage `json:"id"`
	IPv4     string          `json:"ipv4_address"` // Hetzner
	PublicIP string          `json:"public_ip"`    // AWS
}

// regionOf is where a cluster's AWS servers are; it is empty for other providers.
func regionOf(kind string, d Desired) string {
	if kind != AWS {
		return ""
	}
	r, _ := awsRegion(d)
	return r
}

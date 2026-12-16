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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"minikloud/internal/resource"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// ResourceState is the name of the Terraform state that holds one resource of
// an app.
func ResourceState(app, name string) string {
	return "app-" + stateNameRe.ReplaceAllString(strings.ToLower(app), "-") + "-" + stateNameRe.ReplaceAllString(strings.ToLower(name), "-")
}

// ErrResourceChange is returned when applying would destroy or replace
// something that holds data, and nobody allowed that.
var ErrResourceChange = errors.New("resource change needs approval")

var (
	registryOnce sync.Once
	registry     *resource.Registry
	registryErr  error
)

func modules() (*resource.Registry, error) {
	registryOnce.Do(func() { registry, registryErr = resource.Load() })
	return registry, registryErr
}

// resourceRun is a resource made ready to run Terraform on.
type resourceRun struct {
	run     *tfRun
	module  resource.Module
	account store.CloudAccount
	unlock  func()
}

// openResource resolves the resource to its module and account, takes the
// lock of its state, and puts the module and its inputs in the working
// directory. The caller calls done when finished.
func (p *Provisioner) openResource(ctx context.Context, app, name string, r spec.Resource, hosts []string, destroying bool, log io.Writer) (*resourceRun, error) {
	if p.tf == nil {
		return nil, invalid("resources are made with Terraform, and there is neither terraform nor tofu on the PATH")
	}
	reg, err := modules()
	if err != nil {
		return nil, err
	}
	accounts, err := p.store.ListCloudAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var account store.CloudAccount
	for _, a := range accounts {
		if a.Name == r.Account {
			account = a
		}
	}
	prov := ""
	if account.ID != 0 {
		prov = account.Provider
	} else if r.Account != "" {
		return nil, invalid("no cloud account %q", r.Account)
	}
	plan, err := reg.Resolve(prov, resource.Kind(r.Kind), r.Module)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if plan.Module == nil {
		return nil, invalid("%s is met inside the cluster, not by Terraform", name)
	}
	m := *plan.Module
	if account.ID == 0 {
		return nil, invalid("name the cloud account that makes %s", name)
	}
	if account.Provider != m.Provider {
		return nil, invalid("%s is a module for %s, and account %s is at %s", m.ID, m.Provider, account.Name, account.Provider)
	}
	token, err := p.box.Open(account.Token)
	if err != nil {
		return nil, fmt.Errorf("the token of account %s cannot be opened: %w", account.Name, err)
	}
	vars, err := moduleVars(m, app, name, r.Vars, hosts, destroying)
	if err != nil {
		return nil, err
	}

	state := ResourceState(app, name)
	svc := p.tf.States
	if _, _, err := svc.Create(ctx, state); err != nil && !errors.Is(err, store.ErrConflict) {
		return nil, err
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	lock := hex.EncodeToString(id)
	info, _ := json.Marshal(map[string]string{"ID": lock, "Operation": "OperationTypeApply", "Who": "minikloud",
		"Version": "minikloud", "Created": time.Now().UTC().Format(time.RFC3339)})
	if held, err := svc.Lock(ctx, state, info); err != nil {
		if errors.Is(err, store.ErrLocked) {
			return nil, fmt.Errorf("the Terraform state %s is locked by %s: wait for that run to end, or unlock it", state, who(held.LockInfo))
		}
		return nil, err
	}
	unlock := func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := svc.Unlock(bg, state, info); err != nil {
			fmt.Fprintf(log, "Could not release the lock of state %s: %v\n", state, err)
		}
	}
	run := &tfRun{tf: p.tf, dir: p.tf.workDir(state), name: state, lock: lock, env: credentialEnv(account.Provider, string(token)), may: p.guardFor(account.ID), log: log, kind: account.Provider}
	rr := &resourceRun{run: run, module: m, account: account, unlock: unlock}
	if err := run.prepare(ctx); err != nil {
		unlock()
		return nil, err
	}
	// The module's files are the ones this build carries, so a new build
	// brings module changes in, as a plan the next apply shows.
	files, err := m.Files()
	if err != nil {
		unlock()
		return nil, err
	}
	stale, _ := filepath.Glob(filepath.Join(run.dir, "*.tf"))
	for _, f := range stale {
		_ = os.Remove(f)
	}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(run.dir, n), b, 0o600); err != nil {
			unlock()
			return nil, err
		}
	}
	raw, _ := json.MarshalIndent(vars, "", "  ")
	if err := os.WriteFile(filepath.Join(run.dir, "terraform.tfvars.json"), raw, 0o600); err != nil {
		unlock()
		return nil, err
	}
	return rr, nil
}

// done pushes the state back and releases the lock.
func (rr *resourceRun) done(ctx context.Context) error {
	defer rr.unlock()
	return rr.run.push(ctx)
}

// moduleVars turns the spec's text values into what the module takes.
func moduleVars(m resource.Module, app, name string, in map[string]string, hosts []string, destroying bool) (map[string]any, error) {
	out := map[string]any{"name": app + "-" + name}
	keys := make([]string, 0, len(m.Variables))
	for k := range m.Variables {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		def := m.Variables[k]
		v, set := in[k]
		if !set {
			switch {
			case k == "allowed_cidrs":
				cidrs := make([]string, 0, len(hosts))
				for _, h := range hosts {
					cidrs = append(cidrs, h+"/32")
				}
				out[k] = cidrs
				continue
			case def.Type == "size-class" && def.Default != "":
				v = def.Default
			case def.Required:
				return nil, invalid("%s needs variable %q", m.ID, k)
			default:
				continue // the module's own default
			}
		}
		switch def.Type {
		case "bool":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, invalid("variable %q of %s is %q, not true or false", k, m.ID, v)
			}
			out[k] = b
		case "number":
			n, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, invalid("variable %q of %s is %q, not a number", k, m.ID, v)
			}
			out[k] = n
		case "list":
			var list []string
			if strings.HasPrefix(strings.TrimSpace(v), "[") {
				if err := json.Unmarshal([]byte(v), &list); err != nil {
					return nil, invalid("variable %q of %s is not a list: %v", k, m.ID, err)
				}
			} else if v != "" {
				for _, s := range strings.Split(v, ",") {
					list = append(list, strings.TrimSpace(s))
				}
			}
			out[k] = list
		case "size-class":
			if c := m.SizeClasses[v]; c != "" {
				v = c // small, medium and large mean what the provider calls them
			}
			out[k] = v
		default:
			out[k] = v
		}
	}
	if _, ok := m.Variables["deletion_protection"]; ok && destroying {
		out["deletion_protection"] = false
	}
	return out, nil
}

// ApplyResource makes the resource what the spec says, and returns what the
// module gives. If that would destroy or replace something that holds data it
// stops, with ErrResourceChange, unless allow is set.
func (p *Provisioner) ApplyResource(ctx context.Context, app, name string, r spec.Resource, hosts []string, allow bool, log io.Writer) (resource.Applied, error) {
	if err := p.Writable(ctx, r.Account); err != nil {
		return resource.Applied{}, err
	}
	rr, err := p.openResource(ctx, app, name, r, hosts, false, log)
	if err != nil {
		return resource.Applied{}, err
	}
	out, err := rr.apply(ctx, allow, log)
	if perr := rr.done(ctx); err == nil {
		err = perr
	}
	if err != nil {
		return resource.Applied{}, err
	}
	return resource.Applied{Module: rr.module.ID, Account: rr.account.Name, Outputs: out}, nil
}

func (rr *resourceRun) apply(ctx context.Context, allow bool, log io.Writer) (map[string]resource.Value, error) {
	run := rr.run
	fmt.Fprintf(log, "==> Terraform: init (%s)\n", rr.module.ID)
	if err := run.command(ctx, log, "init", "-no-color", "-input=false", "-upgrade"); err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "==> Terraform: plan\n")
	if err := run.command(ctx, log, "plan", "-no-color", "-input=false", "-out=resource.tfplan"); err != nil {
		return nil, err
	}
	if rr.module.DataBearing && !allow {
		var js bytes.Buffer
		if err := run.command(ctx, &js, "show", "-json", "resource.tfplan"); err != nil {
			return nil, err
		}
		if lost := destroyed(js.Bytes()); len(lost) > 0 {
			return nil, fmt.Errorf("%w: applying would destroy or replace %s, and the data in it. Look at the plan above; deploy again allowing resource changes to go ahead", ErrResourceChange, strings.Join(lost, ", "))
		}
	}
	fmt.Fprintf(log, "==> Terraform: apply\n")
	if err := run.command(ctx, log, "apply", "-no-color", "-input=false", "resource.tfplan"); err != nil {
		return nil, err
	}
	var js bytes.Buffer
	if err := run.command(ctx, &js, "output", "-json", "-no-color"); err != nil {
		return nil, err
	}
	var raw map[string]struct {
		Value     any  `json:"value"`
		Sensitive bool `json:"sensitive"`
	}
	if err := json.Unmarshal(js.Bytes(), &raw); err != nil {
		return nil, fmt.Errorf("read the outputs of %s: %w", rr.module.ID, err)
	}
	out := map[string]resource.Value{}
	for k, v := range raw {
		s, ok := v.Value.(string)
		if !ok {
			b, _ := json.Marshal(v.Value)
			s = string(b)
		}
		out[k] = resource.Value{Value: s, Secret: v.Sensitive || rr.module.Outputs[k].Secret}
	}
	return out, nil
}

// destroyed lists what a JSON plan would delete, which includes replacing.
func destroyed(plan []byte) []string {
	var p struct {
		Changes []struct {
			Address string `json:"address"`
			Change  struct {
				Actions []string `json:"actions"`
			} `json:"change"`
		} `json:"resource_changes"`
	}
	if json.Unmarshal(plan, &p) != nil {
		return []string{"(the plan could not be read)"}
	}
	var out []string
	for _, c := range p.Changes {
		for _, a := range c.Change.Actions {
			if a == "delete" {
				out = append(out, c.Address)
				break
			}
		}
	}
	return out
}

// CheckResource compares the resource with the cloud, and lists what differs.
// It changes nothing.
func (p *Provisioner) CheckResource(ctx context.Context, app, name string, r spec.Resource, hosts []string) ([]string, error) {
	rr, err := p.openResource(ctx, app, name, r, hosts, false, io.Discard)
	if err != nil {
		return nil, err
	}
	defer rr.unlock() // a check must not write the state
	run := rr.run
	if err := run.command(ctx, io.Discard, "init", "-no-color", "-input=false", "-upgrade"); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = run.command(ctx, &out, "plan", "-no-color", "-input=false", "-lock=false", "-detailed-exitcode")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil, nil
	case errors.As(err, &exit) && exit.ExitCode() == 2:
		return planLines(out.String()), nil
	}
	return nil, fmt.Errorf("%w: %s", err, lastLines(out.String(), 5))
}

// DestroyResource destroys what a record names, and forgets its state. A
// module that guards against deletion is told not to first.
func (p *Provisioner) DestroyResource(ctx context.Context, rec store.AppResource, hosts []string, log io.Writer) error {
	if err := p.Writable(ctx, rec.Account); err != nil {
		return err
	}
	var vars map[string]string
	_ = json.Unmarshal([]byte(rec.Vars), &vars)
	rr, err := p.openResource(ctx, rec.App, rec.Name, spec.Resource{Kind: rec.Kind, Account: rec.Account, Module: rec.Module, Vars: vars}, hosts, true, log)
	if err != nil {
		return err
	}
	err = func() error {
		run := rr.run
		if err := run.command(ctx, log, "init", "-no-color", "-input=false", "-upgrade"); err != nil {
			return err
		}
		if _, ok := rr.module.Variables["deletion_protection"]; ok {
			fmt.Fprintf(log, "==> Terraform: lift deletion protection\n")
			if err := run.command(ctx, log, "apply", "-no-color", "-input=false", "-auto-approve"); err != nil {
				return err
			}
		}
		fmt.Fprintf(log, "==> Terraform: destroy\n")
		return run.command(ctx, log, "destroy", "-no-color", "-input=false", "-auto-approve")
	}()
	if perr := rr.done(ctx); err == nil {
		err = perr
	}
	if err != nil {
		return err
	}
	return p.tf.States.Delete(ctx, rr.run.name)
}

// ExportResource returns the files to run a resource's module by hand against
// its state: the module, its inputs, and the backend.
func (p *Provisioner) ExportResource(ctx context.Context, rec store.AppResource, hosts []string, address string) (map[string]string, error) {
	reg, err := modules()
	if err != nil {
		return nil, err
	}
	m, ok := reg.Get(rec.Module)
	if !ok {
		return nil, invalid("no module %q", rec.Module)
	}
	var in map[string]string
	_ = json.Unmarshal([]byte(rec.Vars), &in)
	vars, err := moduleVars(m, rec.App, rec.Name, in, hosts, false)
	if err != nil {
		return nil, err
	}
	raw, _ := json.MarshalIndent(vars, "", "  ")
	files, err := m.Files()
	if err != nil {
		return nil, err
	}
	out := map[string]string{"terraform.tfvars.json": string(raw) + "\n"}
	for n, b := range files {
		out[n] = string(b)
	}
	out["backend.tf"] = "terraform {\n  backend \"http\" {\n    address        = " + hclString(address) + "\n" +
		"    lock_address   = " + hclString(address+"/lock") + "\n" +
		"    unlock_address = " + hclString(address+"/lock") + "\n" +
		"    username       = \"minikloud\"\n    # The password is the token of the state: export TF_HTTP_PASSWORD=...\n  }\n}\n"
	out["README.md"] = "# " + rec.App + "/" + rec.Name + " (" + m.ID + ")\n\n" +
		"The module and inputs minikloud applies, and the backend of its state `" + rec.State + "`.\n\n" +
		"1. Get a token for the state from minikloud, and `export TF_HTTP_PASSWORD=<token>`.\n" +
		"2. Give the provider its own credentials (for AWS, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`).\n" +
		"3. `terraform init && terraform plan`. It shows no changes until you change something.\n\n" +
		"`terraform.tfvars.json` holds no secrets. minikloud applies it as it is stored, so a change made here\n" +
		"and not in the app's spec is undone by the next deploy.\n"
	return out, nil
}

// ResourceRunner is the Provisioner as what makes the cloud resources of apps.
type ResourceRunner struct{ p *Provisioner }

// Resources returns the Provisioner as the maker of apps' resources.
func (p *Provisioner) Resources() ResourceRunner { return ResourceRunner{p} }

func (r ResourceRunner) Apply(ctx context.Context, app, name string, res spec.Resource, hosts []string, allow bool, log io.Writer) (resource.Applied, error) {
	return r.p.ApplyResource(ctx, app, name, res, hosts, allow, log)
}

func (r ResourceRunner) Check(ctx context.Context, app, name string, res spec.Resource, hosts []string) ([]string, error) {
	return r.p.CheckResource(ctx, app, name, res, hosts)
}

func (r ResourceRunner) Destroy(ctx context.Context, rec store.AppResource, hosts []string, log io.Writer) error {
	return r.p.DestroyResource(ctx, rec, hosts, log)
}

func (r ResourceRunner) Export(ctx context.Context, rec store.AppResource, hosts []string, address string) (map[string]string, error) {
	return r.p.ExportResource(ctx, rec, hosts, address)
}

// Writable refuses when the named cloud account is read-only.
func (r ResourceRunner) Writable(ctx context.Context, account string) error {
	return r.p.Writable(ctx, account)
}

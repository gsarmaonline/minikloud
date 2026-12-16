package cloud

import (
	"context"
	"errors"
	"fmt"

	"minikloud/internal/store"
)

// A read-only account is enforced in two layers.
//
// The operations that would change something (creating servers, applying a
// resource, ...) ask first, so they are refused before they start, with a
// message that says why. Underneath, the provider's client and the Terraform
// runner carry a guard that asks again before every single write. That is what
// makes the promise: a code path that forgets to ask, or a job that was already
// running when the account was made read-only, is stopped there.

// guard says whether a write at the provider may happen now.
type guard func(context.Context) error

func readOnlyError(name string) error {
	return invalid("the cloud account %s is read-only: minikloud will not create, change or delete anything with it. Turn read-only off in Settings → Cloud accounts to allow that", name)
}

// guardFor reads the account each time it is asked, so turning read-only on
// takes effect at once. An account that cannot be read allows nothing.
func (p *Provisioner) guardFor(accountID int64) guard {
	return func(ctx context.Context) error {
		a, err := p.store.CloudAccount(ctx, accountID)
		if err != nil {
			return fmt.Errorf("could not check whether the cloud account is read-only: %w", err)
		}
		if a.ReadOnly {
			return readOnlyError(a.Name)
		}
		return nil
	}
}

// writable refuses when the account is read-only.
func (p *Provisioner) writable(ctx context.Context, accountID int64) error {
	return p.guardFor(accountID)(ctx)
}

// Writable refuses when the account of that name is read-only. An account that
// does not exist is left for the operation itself to complain about.
func (p *Provisioner) Writable(ctx context.Context, name string) error {
	accounts, err := p.store.ListCloudAccounts(ctx)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if a.Name == name && a.ReadOnly {
			return readOnlyError(a.Name)
		}
	}
	return nil
}

// SetReadOnly turns read-only on or off for an account.
func (p *Provisioner) SetReadOnly(ctx context.Context, accountID int64, on bool) (store.CloudAccount, error) {
	if err := p.store.SetCloudAccountReadOnly(ctx, accountID, on); err != nil {
		return store.CloudAccount{}, err
	}
	return p.store.CloudAccount(ctx, accountID)
}

// guardedProvider is a Provider whose writing methods ask the guard first.
type guardedProvider struct {
	Provider
	may guard
}

func (g guardedProvider) CreateServer(ctx context.Context, s ServerSpec) (Server, error) {
	if err := g.may(ctx); err != nil {
		return Server{}, err
	}
	return g.Provider.CreateServer(ctx, s)
}

func (g guardedProvider) DeleteServer(ctx context.Context, id string) error {
	if err := g.may(ctx); err != nil {
		return err
	}
	return g.Provider.DeleteServer(ctx, id)
}

func (g guardedProvider) SetFirewall(ctx context.Context, f Firewall) error {
	if err := g.may(ctx); err != nil {
		return err
	}
	return g.Provider.SetFirewall(ctx, f)
}

func (g guardedProvider) DeleteFirewall(ctx context.Context, cluster, location string) error {
	if err := g.may(ctx); err != nil {
		return err
	}
	return g.Provider.DeleteFirewall(ctx, cluster, location)
}

// FirewallID keeps the optional FirewallFinder of the provider underneath. It
// only reads.
func (g guardedProvider) FirewallID(ctx context.Context, cluster, location string) (string, bool, error) {
	ff, ok := g.Provider.(FirewallFinder)
	if !ok {
		return "", false, nil
	}
	return ff.FirewallID(ctx, cluster, location)
}

// terraformReads are the Terraform commands that change nothing at a provider.
// Every other command, including one added later, needs the guard's permission.
var terraformReads = map[string]bool{"init": true, "plan": true, "show": true, "output": true}

func (r *tfRun) allowed(ctx context.Context, args []string) error {
	if len(args) > 0 && terraformReads[args[0]] {
		return nil
	}
	if r.may == nil {
		return errors.New("refusing to run Terraform: nothing says whether the cloud account may be written to")
	}
	return r.may(ctx)
}

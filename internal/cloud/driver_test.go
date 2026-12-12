package cloud

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func newNative(prov Provider) *native {
	return &native{prov: prov, poll: time.Millisecond, runningWait: time.Second}
}

func TestNativeDriverCreatesAndOpensTheFirewall(t *testing.T) {
	prov := &fakeProvider{}
	var seen []string
	res, err := newNative(prov).Apply(context.Background(), Desired{
		Cluster: "prod", Location: "fsn1", Rules: rules,
		Servers: []Machine{
			{Name: "prod-1", ID: "500", IP: "198.51.100.50"},
			{Name: "prod-2", Size: "cx22", Image: "ubuntu-24.04"},
		},
		Created: func(_ context.Context, m Machine) error { seen = append(seen, m.Name+"="+m.IP); return nil },
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Servers) != 2 || res.Servers[1].ID != "901" || res.Servers[1].IP != "198.51.100.1" {
		t.Fatalf("result: %+v", res.Servers)
	}
	if len(seen) != 1 || seen[0] != "prod-2=198.51.100.1" {
		t.Errorf("only the new server is announced: %v", seen)
	}
	if f := prov.firewalls[len(prov.firewalls)-1]; strings.Join(f.Peers, ",") != "198.51.100.50,198.51.100.1" || f.Location != "fsn1" {
		t.Errorf("firewall: %+v", f)
	}
}

func TestNativeDriverDeletesAServerItCannotHand(t *testing.T) {
	prov := &fakeProvider{}
	boom := errors.New("database is locked")
	_, err := newNative(prov).Apply(context.Background(), Desired{
		Cluster: "prod", Location: "fsn1", Rules: rules,
		Servers: []Machine{{Name: "prod-1", Size: "cx22"}},
		Created: func(context.Context, Machine) error { return boom },
	}, io.Discard)
	if !errors.Is(err, boom) || len(prov.deleted) != 1 || prov.deleted[0] != "901" || len(prov.firewalls) != 0 {
		t.Fatalf("err %v, deleted %v, firewalls %v", err, prov.deleted, prov.firewalls)
	}
}

func TestNativeDriverRemovalAndTheLastServer(t *testing.T) {
	prov := &fakeProvider{firewallBusy: 2}
	keep := Machine{Name: "prod-1", ID: "901", IP: "198.51.100.1"}
	gone := Machine{Name: "prod-2", ID: "902", IP: "198.51.100.2"}

	res, err := newNative(prov).Apply(context.Background(), Desired{
		Cluster: "prod", Location: "fsn1", Rules: rules, Servers: []Machine{keep}, Remove: []Machine{gone},
	}, io.Discard)
	if err != nil || len(res.Servers) != 1 || len(prov.deleted) != 1 || len(prov.firewallGone) != 0 {
		t.Fatalf("remove one: %v %+v deleted %v", err, res, prov.deleted)
	}
	if f := prov.firewalls[len(prov.firewalls)-1]; strings.Join(f.Peers, ",") != "198.51.100.1" {
		t.Errorf("firewall: %+v", f)
	}

	// No servers left: the firewall goes, after the provider stops refusing.
	res, err = newNative(prov).Apply(context.Background(), Desired{
		Cluster: "prod", Location: "fsn1", Rules: rules, Remove: []Machine{keep},
	}, io.Discard)
	if err != nil || len(res.Servers) != 0 || len(prov.firewallGone) != 1 {
		t.Fatalf("remove the last: %v %+v gone %v", err, res, prov.firewallGone)
	}
}

func TestNativeDriverWithoutACluster(t *testing.T) {
	prov := &fakeProvider{}
	_, err := newNative(prov).Apply(context.Background(), Desired{Remove: []Machine{{Name: "x", ID: "7"}}}, io.Discard)
	if err != nil || len(prov.deleted) != 1 || len(prov.firewalls) != 0 || len(prov.firewallGone) != 0 {
		t.Fatalf("%v deleted %v firewalls %v gone %v", err, prov.deleted, prov.firewalls, prov.firewallGone)
	}
}

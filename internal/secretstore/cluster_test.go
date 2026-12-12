package secretstore

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
)

// fakeCluster plays the OpenBao pod: it answers the commands minikloud runs,
// and remembers what was done to it.
type fakeCluster struct {
	mu          sync.Mutex
	initialized bool
	sealed      bool
	engine      bool
	pod         bool
	calls       []string
	scripts     []string
}

func (f *fakeCluster) RunOnServer(_ context.Context, _ int64, script string, log io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, script)
	switch {
	case strings.Contains(script, "bao status"):
		if !f.pod {
			return nil // no pod: kubectl prints nothing we can read
		}
		io.WriteString(log, `{"initialized":`+boolStr(f.initialized)+`,"sealed":`+boolStr(f.sealed)+`}`)
	case strings.Contains(script, "bao operator init"):
		f.calls = append(f.calls, "init")
		f.initialized, f.sealed = true, true
		io.WriteString(log, `{"unseal_keys_b64":["unseal-key-b64"],"root_token":"hvs.root-token"}`)
	case strings.Contains(script, "bao write sys/unseal"):
		f.calls = append(f.calls, "unseal")
		f.sealed = false
	case strings.Contains(script, "bao secrets enable"):
		f.calls = append(f.calls, "enable")
		f.engine = true
	}
	return nil
}

func (f *fakeCluster) DialServer(context.Context, int64, string) (net.Conn, error) {
	return nil, io.ErrClosedPipe
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (f *fakeCluster) took() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := strings.Join(f.calls, ",")
	f.calls = nil
	return out
}

func TestEnsureSetsUpAndKeepsOpenBaoUnsealed(t *testing.T) {
	ctx := context.Background()
	svc, st := newService(t)
	fc := &fakeCluster{pod: true}
	svc.WithCluster(fc)
	cl, err := st.CreateCluster(ctx, "prod", "tok")
	if err != nil {
		t.Fatal(err)
	}

	// Not installed: nothing is done.
	if err := svc.Ensure(ctx, cl.ID); err != ErrNotInstalled {
		t.Fatalf("not installed: %v", err)
	}
	st.RecordComponent(ctx, cl.ID, "openbao", "0.30.8", "h")

	// A new OpenBao is initialised, unsealed and given an engine, once.
	if err := svc.Ensure(ctx, cl.ID); err != nil {
		t.Fatal(err)
	}
	if got := fc.took(); got != "init,unseal,enable" {
		t.Fatalf("set-up did %q", got)
	}
	keys, err := st.ClusterOpenBao(ctx, cl.ID)
	if err != nil || !keys.Ready {
		t.Fatalf("keys: %+v %v", keys, err)
	}
	if bytes.Contains(keys.UnsealKey, []byte("unseal-key-b64")) || bytes.Contains(keys.RootToken, []byte("hvs.root-token")) {
		t.Fatal("the keys are stored in the clear")
	}
	if err := svc.Ensure(ctx, cl.ID); err != nil || fc.took() != "" {
		t.Fatalf("a second run changed something: %v", err)
	}

	// The unseal key reaches the pod on stdin, never on a command line.
	for _, sc := range fc.scripts {
		if strings.Contains(sc, "sys/unseal") && !strings.Contains(sc, "key=-") {
			t.Fatalf("the key is an argument: %s", sc)
		}
	}

	// A restart seals it: it is unsealed and nothing else is done.
	fc.sealed = true
	if err := svc.Ensure(ctx, cl.ID); err != nil || fc.took() != "unseal" {
		t.Fatalf("after a restart: %v", err)
	}

	// A new volume means a new OpenBao: start again, with new keys.
	fc.initialized, fc.sealed, fc.engine = false, true, false
	if err := svc.Ensure(ctx, cl.ID); err != nil || fc.took() != "init,unseal,enable" {
		t.Fatalf("after its data was lost: %v", err)
	}

	// No pod yet is a wait, not a failure to remember.
	fc.pod = false
	if err := svc.Ensure(ctx, cl.ID); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("no pod: %v", err)
	}

	// Removing the add-on removes the data, so the keys go too.
	st.ForgetComponent(ctx, cl.ID, "openbao")
	if err := svc.Ensure(ctx, cl.ID); err != ErrNotInstalled {
		t.Fatalf("removed: %v", err)
	}
	if _, err := st.ClusterOpenBao(ctx, cl.ID); err == nil {
		t.Fatal("the keys of a removed OpenBao were kept")
	}
}

func TestInitialisedWithoutKeysIsNotGuessedAt(t *testing.T) {
	ctx := context.Background()
	svc, st := newService(t)
	fc := &fakeCluster{pod: true, initialized: true, sealed: true}
	svc.WithCluster(fc)
	cl, _ := st.CreateCluster(ctx, "prod", "tok")
	st.RecordComponent(ctx, cl.ID, "openbao", "0.30.8", "h")
	err := svc.Ensure(ctx, cl.ID)
	if err == nil || !strings.Contains(err.Error(), "does not have its keys") {
		t.Fatalf("%v", err)
	}
	if fc.took() != "" {
		t.Fatal("something was done to an OpenBao minikloud has no keys for")
	}
}

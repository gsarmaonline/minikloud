package backend

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"minikloud/internal/store"
)

type fake struct{ got []string }

func (f *fake) RunOnServer(_ context.Context, id int64, script string, log io.Writer) error {
	f.got = append(f.got, script)
	log.Write([]byte("ran"))
	return nil
}

func TestRouterUsesTheBackendOfTheClustersKind(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c, err := st.CreateCluster(ctx, "main", "tok")
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != store.KindK3s {
		t.Fatalf("a new cluster has kind %q, want %q", c.Kind, store.KindK3s)
	}

	k3s := &fake{}
	r := NewRouter(st, nil, map[string]Runner{store.KindK3s: k3s})
	var out bytes.Buffer
	if err := r.RunOnServer(ctx, c.ID, "kubectl get pods", &out); err != nil || out.String() != "ran" {
		t.Fatalf("run: %q %v", out.String(), err)
	}
	if len(k3s.got) != 1 || k3s.got[0] != "kubectl get pods" {
		t.Fatalf("the k3s backend got %v", k3s.got)
	}

	// A kind this minikloud has no backend for is an error that names it,
	// not a script run somewhere else.
	other := NewRouter(st, nil, map[string]Runner{"kubeconfig": &fake{}})
	err = other.RunOnServer(ctx, c.ID, "kubectl get pods", &out)
	if err == nil || !strings.Contains(err.Error(), `"k3s"`) {
		t.Fatalf("an unknown kind: %v", err)
	}
	if err := r.RunOnServer(ctx, 999, "x", &out); err == nil {
		t.Fatal("a missing cluster ran a script")
	}
}

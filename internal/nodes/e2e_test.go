package nodes

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"minikloud/internal/store"
)

// Runs only with MK_E2E_SSH=host:port (a real sshd with user deploy,
// password testpass123, and sudo that requires the password).
func TestE2ESudoAskpass(t *testing.T) {
	addr := os.Getenv("MK_E2E_SSH")
	if addr == "" {
		t.Skip("MK_E2E_SSH not set")
	}
	fake := &fakeSSHServer{addr: addr}
	m, st, _ := setup(t, fake)
	ctx := context.Background()

	run := func(name, pw, script string) (string, error) {
		n := addAuthNode(t, m, st, fake, name, "deploy", store.AuthPassword, Credentials{Password: pw})
		client, _, err := m.connect(ctx, n)
		if err != nil {
			return "", err
		}
		defer client.Close()
		var out bytes.Buffer
		err = m.rootExec(ctx, client, n, script, commandTimeout, &out, nil)
		return out.String(), err
	}

	out, err := run("ok", "testpass123", "id -u\necho \"user=$(id -un) pw_in_env=${MK_SUDO_PW:-none}\"\nls /tmp/tmp.* 2>/dev/null | wc -l\n")
	t.Logf("output:\n%s", out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "0\n") || !strings.Contains(out, "pw_in_env=none") {
		t.Fatalf("unexpected output %q", out)
	}

	// Wrong login password: fails at SSH auth.
	if _, err := run("bad-login", "nope", "id -u\n"); err == nil || !strings.Contains(err.Error(), "wrong username or password") {
		t.Fatalf("bad login: %v", err)
	}
	t.Log("bad login ->", "ok")
}

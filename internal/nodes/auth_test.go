package nodes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"minikloud/internal/store"
)

func userKey(t *testing.T, passphrase string) (string, ssh.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "test")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block)), sshPub
}

// addAuthNode creates a node that logs in with method/creds.
func addAuthNode(t *testing.T, m *Manager, st *store.Store, fake *fakeSSHServer, name, user, method string, creds Credentials) store.Node {
	t.Helper()
	if err := ValidateCredentials(method, creds); err != nil {
		t.Fatal(err)
	}
	secret, err := m.SealCredentials(method, creds)
	if err != nil {
		t.Fatal(err)
	}
	host, port := splitAddr(t, fake.addr)
	n, err := st.CreateNode(context.Background(), store.Node{
		Name: name, Host: host, Port: port, Username: user, AuthMethod: method, AuthSecret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPasswordLogin(t *testing.T) {
	fake := startFakeSSH(t, "Corr3ct-Horse")
	m, st, _ := setup(t, fake)
	ctx := context.Background()

	n := addAuthNode(t, m, st, fake, "pw-1", "ubuntu", store.AuthPassword, Credentials{Password: "Corr3ct-Horse"})
	if strings.Contains(string(n.AuthSecret), "Corr3ct") {
		t.Fatal("password stored in clear text")
	}
	if got, _ := m.Check(ctx, n.ID); got.Status != store.NodeOnline {
		t.Fatalf("status %s: %s", got.Status, got.LastError)
	}

	bad := addAuthNode(t, m, st, fake, "pw-2", "ubuntu", store.AuthPassword, Credentials{Password: "nope"})
	got, _ := m.Check(ctx, bad.ID)
	if got.Status != store.NodeOffline || !strings.Contains(got.LastError, "wrong username or password") {
		t.Fatalf("wrong password: %s %q", got.Status, got.LastError)
	}
}

func TestPrivateKeyLogin(t *testing.T) {
	fake := startFakeSSH(t, "")
	m, st, _ := setup(t, fake)
	ctx := context.Background()

	plainKey, plainPub := userKey(t, "")
	encKey, encPub := userKey(t, "open sesame")
	fake.trust(plainPub)
	fake.trust(encPub)

	a := addAuthNode(t, m, st, fake, "key-1", "deploy", store.AuthPrivateKey, Credentials{PrivateKey: plainKey})
	b := addAuthNode(t, m, st, fake, "key-2", "deploy", store.AuthPrivateKey, Credentials{PrivateKey: encKey, Passphrase: "open sesame"})
	for _, n := range []store.Node{a, b} {
		if got, _ := m.Check(ctx, n.ID); got.Status != store.NodeOnline {
			t.Fatalf("%s: %s %s", n.Name, got.Status, got.LastError)
		}
	}

	untrusted, _ := userKey(t, "")
	c := addAuthNode(t, m, st, fake, "key-3", "deploy", store.AuthPrivateKey, Credentials{PrivateKey: untrusted})
	if got, _ := m.Check(ctx, c.ID); got.Status != store.NodeOffline || !strings.Contains(got.LastError, "does not accept this private key") {
		t.Fatalf("untrusted key: %s %q", got.Status, got.LastError)
	}
}

func TestValidateCredentials(t *testing.T) {
	encKey, _ := userKey(t, "pass")
	plainKey, pub := userKey(t, "")
	for name, tc := range map[string]struct {
		method string
		creds  Credentials
		want   string
	}{
		"ok key":         {store.AuthPrivateKey, Credentials{PrivateKey: plainKey}, ""},
		"ok encrypted":   {store.AuthPrivateKey, Credentials{PrivateKey: encKey, Passphrase: "pass"}, ""},
		"missing pass":   {store.AuthPrivateKey, Credentials{PrivateKey: encKey}, "enter its passphrase"},
		"wrong pass":     {store.AuthPrivateKey, Credentials{PrivateKey: encKey, Passphrase: "nope"}, "wrong passphrase"},
		"public key":     {store.AuthPrivateKey, Credentials{PrivateKey: string(ssh.MarshalAuthorizedKey(pub))}, "public key"},
		"empty password": {store.AuthPassword, Credentials{}, "password is required"},
		"minikloud key":  {store.AuthMinikloudKey, Credentials{}, ""},
		"unknown method": {"magic", Credentials{}, "unknown auth method"},
	} {
		err := ValidateCredentials(tc.method, tc.creds)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

func TestK3sInstallUsesSudoPassword(t *testing.T) {
	const pw = "Sudo-Pa55-word"
	fake := startFakeSSH(t, pw)
	m, st, _ := setup(t, fake)
	ctx := context.Background()

	n := addAuthNode(t, m, st, fake, "cp-1", "ubuntu", store.AuthPassword, Credentials{Password: pw})
	c := newCluster(t, st, "prod")
	if err := st.SetNodeCluster(ctx, n.ID, &c.ID); err != nil {
		t.Fatal(err)
	}
	job, err := m.StartK3sInstall(ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, st, job.ID)
	if j.Status != store.JobSucceeded {
		t.Fatalf("install: %s %s\n%s", j.Status, j.Error, j.Log)
	}
	if strings.Contains(j.Log, pw) {
		t.Fatal("sudo password leaked into the job log")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.sudoPasswords) == 0 {
		t.Fatal("askpass wrapper not used")
	}
	for _, got := range fake.sudoPasswords {
		if got != pw {
			t.Fatalf("sudo got password %q", got)
		}
	}
	for _, cmd := range fake.commands {
		if strings.Contains(cmd, pw) {
			t.Fatalf("password on a command line: %q", cmd)
		}
		if strings.Contains(cmd, "sudo -n") {
			t.Fatalf("used passwordless sudo for a password login: %q", cmd)
		}
	}
}

func TestSudoAskpassHasNoBackslashes(t *testing.T) {
	// Some login shells (fish) treat backslashes inside single quotes
	// differently; the wrapper must not depend on them.
	if strings.Contains(sudoAskpass, `\`) {
		t.Fatal("sudoAskpass contains a backslash")
	}
}

package backend

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

const goodConfig = `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: "https://k8s.example.com", certificate-authority-data: QUJD}
users:
- name: u
  user: {token: abc}
contexts:
- name: x
  context: {cluster: c, user: u}
current-context: x
`

func TestValidateKubeconfig(t *testing.T) {
	if err := ValidateKubeconfig(goodConfig); err != nil {
		t.Fatal(err)
	}
	eks := strings.Replace(goodConfig, "{token: abc}", "{exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: aws, args: [eks, get-token]}}", 1)
	if err := ValidateKubeconfig(eks); err != nil {
		t.Fatalf("an EKS kubeconfig was refused: %v", err)
	}
	for name, bad := range map[string]string{
		"not yaml":         "a: [",
		"empty":            "apiVersion: v1\n",
		"http server":      strings.Replace(goodConfig, "https://k8s", "http://k8s", 1),
		"ca file":          strings.Replace(goodConfig, "certificate-authority-data: QUJD", "certificate-authority: /etc/ssl/ca.pem", 1),
		"token file":       strings.Replace(goodConfig, "{token: abc}", "{tokenFile: /var/run/secrets/token}", 1),
		"client cert file": strings.Replace(goodConfig, "{token: abc}", "{client-certificate: /a, client-key: /b}", 1),
		"proxy":            strings.Replace(goodConfig, "certificate-authority-data: QUJD", "proxy-url: http://p", 1),
		"any command":      strings.Replace(goodConfig, "{token: abc}", "{exec: {command: /bin/sh, args: [-c, id]}}", 1),
		"too big":          goodConfig + strings.Repeat("#", maxKubeconfig),
	} {
		if err := ValidateKubeconfig(bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// fakeKubectl puts a kubectl on the PATH that reports how it was called.
func fakeKubectl(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestRunPointsKubectlAtTheKubeconfig(t *testing.T) {
	fakeKubectl(t, `echo "config=$(cat "$KUBECONFIG")"; echo "admin=${MINIKLOUD_ADMIN_PASSWORD:-unset}"; echo "$KUBECONFIG" > "$TMPFILE"`)
	record := filepath.Join(t.TempDir(), "path")
	t.Setenv("TMPFILE", record)
	t.Setenv("MINIKLOUD_ADMIN_PASSWORD", "hunter2")

	var out bytes.Buffer
	if err := Run(context.Background(), "the-config", "kubectl get pods\n", &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "config=the-config") {
		t.Errorf("kubectl did not read the kubeconfig: %q", out.String())
	}
	if !strings.Contains(out.String(), "admin=unset") {
		t.Errorf("minikloud's own settings reached the script: %q", out.String())
	}
	path, _ := os.ReadFile(record)
	if _, err := os.Stat(strings.TrimSpace(string(path))); !os.IsNotExist(err) {
		t.Errorf("the kubeconfig file was left behind at %s", path)
	}
}

func TestRunReportsTheLastLine(t *testing.T) {
	fakeKubectl(t, "echo noise; echo 'error: forbidden: no access to pods' ; exit 1")
	err := Run(context.Background(), "x", "kubectl get pods\n", &bytes.Buffer{})
	if err == nil || err.Error() != "forbidden: no access to pods" {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingKubectlSaysSo(t *testing.T) {
	dir := t.TempDir() // sh, and no kubectl
	if err := os.Symlink("/bin/sh", filepath.Join(dir, "sh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	err := Run(context.Background(), "x", "kubectl get pods\n", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "kubectl is not installed") {
		t.Fatalf("err = %v", err)
	}
}

func TestKubeconfigBackendOpensTheSealedConfig(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, err := secrets.LoadOrCreate(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := SealKubeconfig(box, "SECRET-CONFIG")
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateKubeconfigCluster(ctx, "eks", sealed)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != store.KindKubeconfig || strings.Contains(c.Kubeconfig, "SECRET-CONFIG") || !c.Reachable() {
		t.Fatalf("stored cluster: %+v", c)
	}
	fakeKubectl(t, `cat "$KUBECONFIG"`)
	var out bytes.Buffer
	if err := NewKubeconfig(st, box).RunOnServer(ctx, c.ID, "kubectl get pods\n", &out); err != nil || out.String() != "SECRET-CONFIG" {
		t.Fatalf("run: %q %v", out.String(), err)
	}
	if CapabilitiesOf(c.Kind) != (Capabilities{}) || !CapabilitiesOf(store.KindK3s).Platform {
		t.Error("capabilities by kind are wrong")
	}
}

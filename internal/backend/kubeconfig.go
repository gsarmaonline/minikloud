package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"minikloud/internal/secrets"
	"minikloud/internal/store"
)

const maxKubeconfig = 64 << 10

// execAllowed are the credential helpers a kubeconfig may run. A kubeconfig
// can name any command to fetch a token, and that command would run as
// minikloud on its own host.
var execAllowed = map[string]bool{
	"aws": true, "aws-iam-authenticator": true, "gke-gcloud-auth-plugin": true, "gcloud": true,
	"kubelogin": true, "az": true, "doctl": true, "kubectl-oidc_login": true,
}

// ValidateKubeconfig checks that a kubeconfig is safe to run kubectl with.
// Everything it needs must be in the file: a path to a certificate, key or
// token file would read a file of the host, and send it to whatever server
// the file names.
func ValidateKubeconfig(text string) error {
	if len(text) > maxKubeconfig {
		return errors.New("the kubeconfig is too large")
	}
	var cfg struct {
		Clusters []struct {
			Name    string         `yaml:"name"`
			Cluster map[string]any `yaml:"cluster"`
		} `yaml:"clusters"`
		Users []struct {
			Name string         `yaml:"name"`
			User map[string]any `yaml:"user"`
		} `yaml:"users"`
		Contexts []any `yaml:"contexts"`
	}
	if err := yaml.Unmarshal([]byte(text), &cfg); err != nil {
		return fmt.Errorf("the kubeconfig is not valid YAML: %w", err)
	}
	if len(cfg.Clusters) == 0 || len(cfg.Users) == 0 || len(cfg.Contexts) == 0 {
		return errors.New("the kubeconfig needs a cluster, a user and a context")
	}
	for _, c := range cfg.Clusters {
		if _, ok := c.Cluster["certificate-authority"]; ok {
			return fmt.Errorf("cluster %q names a certificate file; use certificate-authority-data", c.Name)
		}
		if _, ok := c.Cluster["proxy-url"]; ok {
			return fmt.Errorf("cluster %q uses a proxy, which is not supported", c.Name)
		}
		if s, _ := c.Cluster["server"].(string); !strings.HasPrefix(s, "https://") {
			return fmt.Errorf("cluster %q needs an https server address", c.Name)
		}
	}
	for _, u := range cfg.Users {
		for _, key := range []string{"client-certificate", "client-key", "tokenFile", "auth-provider", "username", "password"} {
			if _, ok := u.User[key]; ok {
				return fmt.Errorf("user %q uses %s, which is not supported: use a token, client-certificate-data and client-key-data, or an exec helper", u.Name, key)
			}
		}
		if ex, ok := u.User["exec"].(map[string]any); ok {
			cmd, _ := ex["command"].(string)
			if !execAllowed[filepath.Base(cmd)] {
				return fmt.Errorf("user %q runs %q to get credentials; only %s may be used", u.Name, cmd, allowedList())
			}
		}
	}
	return nil
}

func allowedList() string {
	names := make([]string, 0, len(execAllowed))
	for n := range execAllowed {
		names = append(names, n)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// SealKubeconfig encrypts a kubeconfig for the clusters table.
func SealKubeconfig(box *secrets.Box, text string) (string, error) {
	sealed, err := box.Seal([]byte(text))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Kubeconfig runs scripts from the minikloud host, against the cluster a
// kubeconfig names. kubectl must be installed on the host.
type Kubeconfig struct {
	store *store.Store
	box   *secrets.Box
}

// NewKubeconfig returns the backend of kubeconfig clusters.
func NewKubeconfig(st *store.Store, box *secrets.Box) *Kubeconfig {
	return &Kubeconfig{store: st, box: box}
}

// RunOnServer implements Runner.
func (k *Kubeconfig) RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error {
	c, err := k.store.Cluster(ctx, clusterID)
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(c.Kubeconfig)
	if err != nil {
		return fmt.Errorf("cluster %s has no usable kubeconfig", c.Name)
	}
	plain, err := k.box.Open(raw)
	if err != nil {
		return fmt.Errorf("cluster %s: its kubeconfig cannot be opened: %w", c.Name, err)
	}
	return Run(ctx, string(plain), script, log)
}

// preamble stops early, with a message, where kubectl is missing.
const preamble = `command -v kubectl >/dev/null 2>&1 || { echo "error: kubectl is not installed on the host that runs minikloud"; exit 1; }
`

// Run runs a script with kubectl pointed at a kubeconfig. It is what
// RunOnServer does, for a kubeconfig that is not stored yet.
func Run(ctx context.Context, kubeconfig, script string, log io.Writer) error {
	dir, err := os.MkdirTemp("", "minikloud-kube-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = strings.NewReader(preamble + script)
	cmd.Env = append(scrubbedEnv(), "KUBECONFIG="+path)
	tail := &lastLine{}
	w := io.MultiWriter(log, tail)
	cmd.Stdout, cmd.Stderr = w, w
	err = cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if msg := tail.get(); msg != "" {
		return errors.New(msg)
	}
	return err
}

// scrubbedEnv is the environment of minikloud without its own settings: the
// admin password and the keys are not for the scripts, but a credential
// helper needs the rest (PATH, HOME, the AWS_ variables).
func scrubbedEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "MINIKLOUD_") || strings.HasPrefix(kv, "KUBECONFIG=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Check tries a kubeconfig: it must reach the cluster and be allowed to
// create namespaces, which is what deploying an app needs. It returns a short
// description of the cluster.
func Check(ctx context.Context, kubeconfig string) (string, error) {
	var out bytes.Buffer
	err := Run(ctx, kubeconfig, `set -u
exec 2>&1
out=$(kubectl get nodes -o name --request-timeout=20s </dev/null 2>&1) || { echo "error: $(echo "$out" | tail -n 1)"; exit 1; }
echo "$(echo "$out" | wc -l | tr -d ' ') node(s)"
kubectl auth can-i create namespaces --request-timeout=20s </dev/null | grep -qx yes || { echo "error: the credentials cannot create namespaces; minikloud needs cluster admin"; exit 1; }
`, &out)
	text := strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSpace(out.String()), "\n", ", ")), " ")
	if err != nil {
		return "", err
	}
	return text, nil
}

type lastLine struct {
	mu  sync.Mutex
	buf []byte
}

func (w *lastLine) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	if len(w.buf) > 4096 {
		w.buf = w.buf[len(w.buf)-4096:]
	}
	return len(p), nil
}

func (w *lastLine) get() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(w.buf)), "\n")
	return strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "error: ")
}

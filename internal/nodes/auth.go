package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"minikloud/internal/store"
)

// Credentials are the secrets for the password and private_key methods.
// They are stored sealed (see secrets.Box) and never returned by the API.
type Credentials struct {
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

// ValidateCredentials checks that creds fit the method, and that a private
// key parses (with its passphrase). Errors are safe to show to the user.
func ValidateCredentials(method string, creds Credentials) error {
	switch method {
	case store.AuthMinikloudKey:
		return nil
	case store.AuthPassword:
		if creds.Password == "" {
			return errors.New("password is required")
		}
		return nil
	case store.AuthPrivateKey:
		_, err := parsePrivateKey(creds)
		return err
	default:
		return fmt.Errorf("unknown auth method %q", method)
	}
}

func parsePrivateKey(creds Credentials) (ssh.Signer, error) {
	key := strings.TrimSpace(creds.PrivateKey)
	if key == "" {
		return nil, errors.New("private key is required")
	}
	if strings.HasPrefix(key, "ssh-") || strings.HasPrefix(key, "ecdsa-") {
		return nil, errors.New("that is a public key; paste the private key (it starts with -----BEGIN)")
	}
	var signer ssh.Signer
	var err error
	if creds.Passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key), []byte(creds.Passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey([]byte(key))
	}
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return nil, errors.New("the private key is encrypted: enter its passphrase")
	case err != nil && strings.Contains(err.Error(), "password incorrect"):
		return nil, errors.New("wrong passphrase for the private key")
	case err != nil:
		return nil, fmt.Errorf("invalid private key: %v", err)
	}
	return signer, nil
}

// SealCredentials encrypts creds for storage. It returns nil for the
// minikloud_key method, which has no secret.
func (m *Manager) SealCredentials(method string, creds Credentials) ([]byte, error) {
	if method == store.AuthMinikloudKey {
		return nil, nil
	}
	// Keep only the fields this method uses.
	switch method {
	case store.AuthPassword:
		creds = Credentials{Password: creds.Password}
	case store.AuthPrivateKey:
		creds = Credentials{PrivateKey: strings.TrimSpace(creds.PrivateKey) + "\n", Passphrase: creds.Passphrase}
	}
	plain, err := json.Marshal(creds)
	if err != nil {
		return nil, err
	}
	return m.box.Seal(plain)
}

func (m *Manager) credentials(node store.Node) (Credentials, error) {
	var c Credentials
	if node.AuthMethod == store.AuthMinikloudKey || len(node.AuthSecret) == 0 {
		return c, nil
	}
	plain, err := m.box.Open(node.AuthSecret)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(plain, &c)
}

// authMethods returns how to log in to node.
func (m *Manager) authMethods(node store.Node) ([]ssh.AuthMethod, error) {
	switch node.AuthMethod {
	case store.AuthMinikloudKey, "":
		return []ssh.AuthMethod{ssh.PublicKeys(m.signer)}, nil
	case store.AuthPassword:
		creds, err := m.credentials(node)
		if err != nil {
			return nil, err
		}
		return passwordAuth(creds.Password), nil
	case store.AuthPrivateKey:
		creds, err := m.credentials(node)
		if err != nil {
			return nil, err
		}
		signer, err := parsePrivateKey(creds)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		return nil, fmt.Errorf("unknown auth method %q", node.AuthMethod)
	}
}

// passwordAuth tries keyboard-interactive before password: in the other
// order, x/crypto/ssh reports a protocol error instead of an auth failure
// when the password is wrong.
func passwordAuth(password string) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			return answers, nil
		}),
		ssh.Password(password),
	}
}

// connect logs in to node with its configured method.
func (m *Manager) connect(ctx context.Context, node store.Node) (*ssh.Client, string, error) {
	auth, err := m.authMethods(node)
	if err != nil {
		return nil, "", err
	}
	client, hostKey, err := m.dial(ctx, node, auth...)
	if errors.Is(err, errAuth) {
		switch node.AuthMethod {
		case store.AuthPassword:
			return nil, "", errors.New("authentication failed: wrong username or password")
		case store.AuthPrivateKey:
			return nil, "", errors.New("authentication failed: the node does not accept this private key for this user")
		}
	}
	return client, hostKey, err
}

// sudoAskpass runs `sudo -A sh -s` as the login user, with the password
// as the first line of stdin. A temporary askpass helper prints it from the
// environment, so the password is never on a command line, in a file, or
// in the root shell's environment (sudo resets the environment).
// It contains no backslashes, so any login shell passes it through intact.
const sudoAskpass = `IFS= read -r MK_SUDO_PW || exit 1
export MK_SUDO_PW
a=$(mktemp) || exit 1
trap 'rm -f "$a"' EXIT
{ echo '#!/bin/sh'; echo 'exec printenv MK_SUDO_PW'; } > "$a"
chmod 700 "$a"
SUDO_ASKPASS="$a" sudo -A sh -s`

// rootExec runs script as root on node via `sh -s`: directly for root,
// with the stored password for password logins, and with `sudo -n`
// (passwordless sudo) otherwise.
func (m *Manager) rootExec(ctx context.Context, client *ssh.Client, node store.Node, script string, timeout time.Duration, stdout, stderr io.Writer) error {
	switch {
	case node.Username == "root":
		return exec(ctx, client, "sh -s", script, timeout, stdout, stderr)
	case node.AuthMethod == store.AuthPassword:
		creds, err := m.credentials(node)
		if err != nil {
			return err
		}
		return exec(ctx, client, "sh -c "+shellQuote(sudoAskpass), creds.Password+"\n"+script, timeout, stdout, stderr)
	default:
		return exec(ctx, client, "sudo -n sh -s", script, timeout, stdout, stderr)
	}
}

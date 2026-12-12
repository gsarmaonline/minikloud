package secretstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// bao keeps secrets in an OpenBao (or Vault) server, in a KV version 2
// engine. minikloud only uses the HTTP API, so any server that speaks it works.
type bao struct {
	addr  string
	mount string
	token string
	http  *http.Client
	// kind is what Kind reports; empty means OpenBao on an address.
	kind string
	// onSealed is called once when the server says it is sealed, so it can
	// be unsealed; the request is then tried again.
	onSealed func(ctx context.Context) error
}

// NewOpenBao returns a backend for the KV v2 engine at mount of the server at
// address, reached with token.
func NewOpenBao(address, mount, token string) (Backend, error) {
	u, err := url.Parse(strings.TrimRight(address, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the OpenBao address must be a URL such as https://bao.example.com:8200")
	}
	mount = strings.Trim(mount, "/")
	if mount == "" {
		mount = "secret"
	}
	if token == "" {
		return nil, errors.New("an OpenBao token is needed")
	}
	return &bao{addr: u.String(), mount: mount, token: token, http: &http.Client{Timeout: 20 * time.Second}}, nil
}

func (b *bao) Kind() string {
	if b.kind != "" {
		return b.kind
	}
	return OpenBao
}

type baoError struct {
	status int
	msg    string
}

func (e *baoError) Error() string { return fmt.Sprintf("OpenBao answered %d: %s", e.status, e.msg) }

// do sends one request and decodes the JSON answer into out, when given.
func (b *bao) do(ctx context.Context, method, path string, body, out any) error {
	err := b.send(ctx, method, path, body, out)
	var be *baoError
	if b.onSealed != nil && errors.As(err, &be) && be.status == http.StatusServiceUnavailable {
		if uerr := b.onSealed(ctx); uerr != nil {
			return fmt.Errorf("OpenBao is sealed and could not be unsealed: %w", uerr)
		}
		return b.send(ctx, method, path, body, out)
	}
	return err
}

func (b *bao) send(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.addr+"/v1/"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Token", b.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(data, &e)
		return &baoError{resp.StatusCode, strings.Join(e.Errors, "; ")}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (b *bao) Get(ctx context.Context, path string) (map[string]string, error) {
	var res struct {
		Data struct {
			Data     map[string]any `json:"data"`
			Metadata struct {
				DeletionTime string `json:"deletion_time"`
				Destroyed    bool   `json:"destroyed"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := b.do(ctx, http.MethodGet, b.mount+"/data/"+path, nil, &res); err != nil {
		return nil, err
	}
	if res.Data.Metadata.DeletionTime != "" || res.Data.Metadata.Destroyed || res.Data.Data == nil {
		return nil, ErrNotFound
	}
	out := make(map[string]string, len(res.Data.Data))
	for k, v := range res.Data.Data {
		if s, ok := v.(string); ok {
			out[k] = s
		} else {
			j, _ := json.Marshal(v)
			out[k] = string(j)
		}
	}
	return out, nil
}

func (b *bao) Put(ctx context.Context, path string, fields map[string]string) error {
	return b.do(ctx, http.MethodPost, b.mount+"/data/"+path, map[string]any{"data": fields}, nil)
}

// Delete removes the secret and all its versions.
func (b *bao) Delete(ctx context.Context, path string) error {
	return b.do(ctx, http.MethodDelete, b.mount+"/metadata/"+path, nil, nil)
}

// List walks the engine's folders and returns the full name of every secret.
func (b *bao) List(ctx context.Context) ([]string, error) {
	var out []string
	var walk func(prefix string) error
	walk = func(prefix string) error {
		var res struct {
			Data struct {
				Keys []string `json:"keys"`
			} `json:"data"`
		}
		err := b.do(ctx, "LIST", b.mount+"/metadata/"+prefix, nil, &res)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, k := range res.Data.Keys {
			if strings.HasSuffix(k, "/") {
				if err := walk(prefix + k); err != nil {
					return err
				}
				continue
			}
			out = append(out, prefix+k)
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// Check reads the token's own details, which any valid token may do, then
// makes sure the engine is there and is version 2.
func (b *bao) Check(ctx context.Context) error {
	if err := b.do(ctx, http.MethodGet, "auth/token/lookup-self", nil, nil); err != nil {
		var be *baoError
		if errors.As(err, &be) && be.status == http.StatusForbidden {
			return errors.New("OpenBao did not accept the token")
		}
		return err
	}
	var res struct {
		Data struct {
			Options map[string]string `json:"options"`
			Type    string            `json:"type"`
		} `json:"data"`
	}
	if err := b.do(ctx, http.MethodGet, "sys/internal/ui/mounts/"+b.mount, nil, &res); err != nil {
		var be *baoError
		if errors.Is(err, ErrNotFound) || (errors.As(err, &be) && be.status == http.StatusForbidden) {
			return fmt.Errorf("the token cannot use a secrets engine at %q: it does not exist, or the token's policy does not allow it", b.mount)
		}
		return err
	}
	if res.Data.Type != "kv" || res.Data.Options["version"] != "2" {
		return fmt.Errorf("the engine at %q is not a KV version 2 engine", b.mount)
	}
	return nil
}

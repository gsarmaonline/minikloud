// Package cli is the mk command-line tool: a thin client of minikloud's HTTP
// API. Every command is one or a few API calls.
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config is what mk keeps between runs.
type Config struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func configPath() (string, error) {
	if p := os.Getenv("MK_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "minikloud", "config.json"), nil
}

func loadConfig() Config {
	var c Config
	if p, err := configPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &c)
		}
	}
	return c
}

func saveConfig(c Config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

// APIError is an error answer from the server.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return e.Msg }

// Client talks to one minikloud server.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

func newClient(base, token string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 3 * time.Minute}}
}

// normalizeURL turns "mk.example.com" into "https://mk.example.com", and keeps
// plain http for the loopback addresses an SSH tunnel gives.
func normalizeURL(u string) (string, error) {
	u = strings.TrimSpace(u)
	if u == "" {
		return "", errors.New("no server: run `mk login <url>`")
	}
	if !strings.Contains(u, "://") {
		host := u
		if i := strings.IndexAny(host, "/:"); i >= 0 {
			host = host[:i]
		}
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			u = "http://" + u
		} else {
			u = "https://" + u
		}
	}
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return "", fmt.Errorf("%q is not a server address", u)
	}
	return strings.TrimRight(p.String(), "/"), nil
}

// Do sends a JSON request and decodes a JSON answer into out (when not nil).
func (c *Client) Do(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.Base+path, body)
	if err != nil {
		return err
	}
	// The server refuses a POST that is not JSON, even with no body.
	if in != nil || method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach %s: %w", c.Base, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if res.StatusCode >= 300 {
		return apiError(res.StatusCode, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = data
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unexpected answer from the server: %w", err)
	}
	return nil
}

func apiError(status int, data []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	msg := ""
	if json.Unmarshal(data, &e) == nil {
		msg = e.Error
	}
	if msg == "" {
		msg = strings.TrimSpace(string(data))
		if len(msg) > 200 || msg == "" {
			msg = http.StatusText(status)
		}
	}
	if status == http.StatusUnauthorized {
		msg += " (run `mk login`)"
	}
	return &APIError{Status: status, Msg: msg}
}

// Job is a background job on the server.
type Job struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	Log        string     `json:"log"`
	Error      string     `json:"error"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// Follow prints a job's log as it grows and returns when the job ends. A
// failed job is an error.
func (c *Client) Follow(w io.Writer, id int64) error {
	printed := 0
	for {
		var j Job
		if err := c.Do("GET", fmt.Sprintf("/api/jobs/%d", id), nil, &j); err != nil {
			return err
		}
		if len(j.Log) > printed {
			_, _ = io.WriteString(w, j.Log[printed:])
			printed = len(j.Log)
		}
		switch j.Status {
		case "running":
			time.Sleep(1500 * time.Millisecond)
		case "succeeded":
			if printed > 0 && !strings.HasSuffix(j.Log, "\n") {
				fmt.Fprintln(w)
			}
			return nil
		default:
			if printed > 0 && !strings.HasSuffix(j.Log, "\n") {
				fmt.Fprintln(w)
			}
			if j.Error != "" {
				return fmt.Errorf("job %d failed: %s", id, j.Error)
			}
			return fmt.Errorf("job %d %s", id, j.Status)
		}
	}
}

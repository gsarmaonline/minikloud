package gitsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A repository hosted by the Forgejo of a cluster is written
// forgejo://<cluster>/<owner>/<name>. Nothing is exposed for it: git talks to
// a port on the minikloud host's loopback, which carries each connection
// through the cluster's server node to the Forgejo service.

// ForgeDial opens a connection to the Forgejo of a cluster.
type ForgeDial func(ctx context.Context, cluster int64) (net.Conn, error)

var forgeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// parseForge reads a forgejo:// address into the cluster and the repository path.
func parseForge(raw string) (cluster int64, path string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "forgejo" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return 0, "", errors.New("the Forgejo repository is forgejo://<cluster id>/<owner>/<name>")
	}
	cluster, err = strconv.ParseInt(u.Host, 10, 64)
	if err != nil || cluster < 1 {
		return 0, "", errors.New("the Forgejo repository starts with the id of the cluster: forgejo://<cluster id>/<owner>/<name>")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return 0, "", errors.New("the Forgejo repository is forgejo://<cluster id>/<owner>/<name>")
	}
	owner, name := parts[0], strings.TrimSuffix(parts[1], ".git")
	if !forgeName.MatchString(owner) || !forgeName.MatchString(name) || strings.Contains(owner+name, "..") {
		return 0, "", errors.New("the owner or the name of the repository is not valid")
	}
	return cluster, owner + "/" + name + ".git", nil
}

// WithForge sets how the Forgejo of a cluster is reached.
func (s *Service) WithForge(dial ForgeDial) *Service {
	s.forgeDial = dial
	return s
}

// forgeURL turns a forgejo:// address into an http one on the loopback tunnel
// of its cluster, starting the tunnel the first time.
func (s *Service) forgeURL(raw string) (string, error) {
	cluster, path, err := parseForge(raw)
	if err != nil {
		return "", err
	}
	if s.forgeDial == nil {
		return "", errors.New("this minikloud cannot reach a cluster's Forgejo")
	}
	s.forgeMu.Lock()
	defer s.forgeMu.Unlock()
	port, ok := s.forgePorts[cluster]
	if !ok {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		port = l.Addr().(*net.TCPAddr).Port
		if s.forgePorts == nil {
			s.forgePorts = map[int64]int{}
		}
		s.forgePorts[cluster] = port
		go s.forgeServe(l, cluster)
	}
	return fmt.Sprintf("http://127.0.0.1:%d/%s", port, path), nil
}

func (s *Service) forgeServe(l net.Listener, cluster int64) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			up, err := s.forgeDial(ctx, cluster)
			cancel()
			if err != nil {
				s.logger.Warn("git sync: reach Forgejo", "cluster", cluster, "err", err)
				return
			}
			defer up.Close()
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
			go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
			<-done
		}()
	}
}

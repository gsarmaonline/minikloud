package nodes

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// tunnels keeps one SSH connection per cluster server, so a page that loads
// fifty files does not log in fifty times.
type tunnels struct {
	mu      sync.Mutex
	clients map[int64]*ssh.Client
}

// DialServer opens a TCP connection to addr as the k3s server node of a
// cluster sees it. That reaches Services by their ClusterIP, which is how
// minikloud talks to the web UIs inside a cluster without exposing them.
func (m *Manager) DialServer(ctx context.Context, clusterID int64, addr string) (net.Conn, error) {
	for attempt := 0; ; attempt++ {
		client, err := m.tunnel(ctx, clusterID)
		if err != nil {
			return nil, err
		}
		conn, err := client.Dial("tcp", addr)
		if err == nil {
			return conn, nil
		}
		// The connection may have died since it was last used: drop it and
		// log in again once.
		m.tunnels.drop(clusterID, client)
		if attempt > 0 {
			return nil, fmt.Errorf("reach %s through the server node: %w", addr, err)
		}
	}
}

func (m *Manager) tunnel(ctx context.Context, clusterID int64) (*ssh.Client, error) {
	t := &m.tunnels
	t.mu.Lock()
	defer t.mu.Unlock()
	if c := t.clients[clusterID]; c != nil {
		// A connection that went quiet may be dead: ask before trusting it.
		if alive(c) {
			return c, nil
		}
		c.Close()
		delete(t.clients, clusterID)
	}
	cl, err := m.store.Cluster(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	server, err := m.ServerNode(ctx, cl)
	if err != nil {
		return nil, fmt.Errorf("cluster %s has no k3s server", cl.Name)
	}
	client, _, err := m.connect(ctx, server)
	if err != nil {
		return nil, err
	}
	if t.clients == nil {
		t.clients = map[int64]*ssh.Client{}
	}
	t.clients[clusterID] = client
	return client, nil
}

func (t *tunnels) drop(clusterID int64, client *ssh.Client) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clients[clusterID] == client {
		delete(t.clients, clusterID)
	}
	client.Close()
}

// alive asks the server a question and waits a few seconds for the answer.
func alive(c *ssh.Client) bool {
	ok := make(chan bool, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		ok <- err == nil
	}()
	select {
	case v := <-ok:
		return v
	case <-time.After(5 * time.Second):
		return false
	}
}

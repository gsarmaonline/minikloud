package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var ErrConflict = errors.New("already exists")

// Node statuses.
const (
	NodePending = "pending" // never contacted
	NodeOnline  = "online"
	NodeOffline = "offline"
)

// NodeFacts is what minikloud learns about a node when it connects.
type NodeFacts struct {
	Hostname string `json:"hostname,omitempty"`
	OS       string `json:"os,omitempty"`
	Kernel   string `json:"kernel,omitempty"`
	Arch     string `json:"arch,omitempty"`
	CPUs     int    `json:"cpus,omitempty"`
	MemoryMB int    `json:"memory_mb,omitempty"`
	UptimeS  int64  `json:"uptime_s,omitempty"`
	// DiskFreeMB and DiskTotalMB describe the filesystem holding /var/lib,
	// where k3s keeps images, volumes and etcd.
	DiskFreeMB  int `json:"disk_free_mb,omitempty"`
	DiskTotalMB int `json:"disk_total_mb,omitempty"`
}

// RecommendedFreeDiskMB is the free space a node needs for k3s, the platform
// bundle and a few apps. The platform alone pulls about 9 GB of images, and a
// kubelet evicts pods once free space drops under 15%, so a smaller disk
// fails in ways that look like app errors.
const RecommendedFreeDiskMB = 20 * 1024

// LowDisk reports whether the node was seen with less free disk than
// recommended. A node whose disk was not read is not low.
func (f NodeFacts) LowDisk() bool {
	return f.DiskTotalMB > 0 && f.DiskFreeMB < RecommendedFreeDiskMB
}

type Node struct {
	ID            int64
	Name          string
	Host          string
	Port          int
	Username      string
	HostKey       string // authorized_keys format; empty until first contact
	Status        string
	LastError     string
	LastCheckedAt *time.Time
	Facts         NodeFacts
	CreatedAt     time.Time

	// AuthMethod is AuthMinikloudKey, AuthPassword, or AuthPrivateKey.
	// AuthSecret holds the sealed credentials (nil for AuthMinikloudKey).
	AuthMethod string
	AuthSecret []byte

	// Cloud is true for a server minikloud created at a cloud provider.
	Cloud bool

	// PublicHost is the public address of a server that is reached on the
	// tailnet (Host is then its tailnet address). Empty otherwise.
	PublicHost string

	ClusterID  *int64
	K3sRole    string // "", K3sServer, K3sAgent
	K3sStatus  string // K3sNone, K3sInstalling, ...
	K3sVersion string
}

// SSH authentication methods.
const (
	AuthMinikloudKey = "minikloud_key"
	AuthPassword     = "password"
	AuthPrivateKey   = "private_key"
)

// k3s roles and statuses.
const (
	K3sServer = "server"
	K3sAgent  = "agent"

	K3sNone         = "none"
	K3sInstalling   = "installing"
	K3sInstalled    = "installed"
	K3sFailed       = "failed"
	K3sUninstalling = "uninstalling"
)

// NodeCheck is the result of contacting a node.
type NodeCheck struct {
	Status    string
	LastError string
	Facts     *NodeFacts // nil keeps the previous facts
	HostKey   string     // saved only if the node has no host key yet
	CheckedAt time.Time
}

const nodeColumns = `id, name, host, port, username, host_key, status, last_error, last_checked_at, facts, created_at, cluster_id, k3s_role, k3s_status, k3s_version, auth_method, auth_secret, EXISTS(SELECT 1 FROM cloud_servers WHERE node_id = nodes.id), public_host`

func (s *Store) CreateNode(ctx context.Context, n Node) (Node, error) {
	now := time.Now()
	if n.AuthMethod == "" {
		n.AuthMethod = AuthMinikloudKey
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO nodes (name, host, port, username, status, created_at, auth_method, auth_secret)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		n.Name, n.Host, n.Port, n.Username, NodePending, now.Unix(), n.AuthMethod, n.AuthSecret)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Node{}, ErrConflict
		}
		return Node{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Node{}, err
	}
	return s.Node(ctx, id)
}

func (s *Store) Node(ctx context.Context, id int64) (Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE id = ?`, id)
	if err != nil {
		return Node{}, err
	}
	nodes, err := scanNodes(rows)
	if err != nil {
		return Node{}, err
	}
	if len(nodes) == 0 {
		return Node{}, ErrNotFound
	}
	return nodes[0], nil
}

func (s *Store) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return scanNodes(rows)
}

// DeleteNode removes a node. Nodes with k3s on them cannot be removed;
// uninstall k3s first so the cluster stays consistent.
func (s *Store) DeleteNode(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ? AND k3s_status = 'none'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Node(ctx, id); err != nil {
			return err
		}
		return ErrK3sPresent
	}
	return nil
}

var ErrK3sPresent = errors.New("node has k3s; uninstall k3s first")

// RecordNodeCheck stores the outcome of contacting a node.
func (s *Store) RecordNodeCheck(ctx context.Context, id int64, c NodeCheck) error {
	var facts sql.NullString
	if c.Facts != nil {
		b, err := json.Marshal(c.Facts)
		if err != nil {
			return err
		}
		facts = sql.NullString{String: string(b), Valid: true}
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET
		     status = ?,
		     last_error = ?,
		     last_checked_at = ?,
		     facts = COALESCE(?, facts),
		     host_key = CASE WHEN host_key = '' THEN ? ELSE host_key END
		 WHERE id = ?`,
		c.Status, c.LastError, c.CheckedAt.Unix(), facts, c.HostKey, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNodeAuth changes how minikloud logs in to a node.
func (s *Store) SetNodeAuth(ctx context.Context, id int64, username, method string, secret []byte) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET username = ?, auth_method = ?, auth_secret = ? WHERE id = ?`,
		username, method, secret, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNodeHost changes the address minikloud logs in at, and keeps the old one
// as the public address. The server is the same, so its host key stays.
func (s *Store) SetNodeHost(ctx context.Context, id int64, host string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET public_host = host, host = ? WHERE id = ?`, host, id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return ErrConflict
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetNodeHostKey forgets the saved host key, so the next contact trusts
// whatever key the node presents. Use after a node is legitimately rebuilt.
func (s *Store) ResetNodeHostKey(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET host_key = '' WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanNodes(rows *sql.Rows) ([]Node, error) {
	defer rows.Close()
	var out []Node
	for rows.Next() {
		var n Node
		var checked sql.NullInt64
		var facts string
		var created int64
		var clusterID sql.NullInt64
		if err := rows.Scan(&n.ID, &n.Name, &n.Host, &n.Port, &n.Username, &n.HostKey,
			&n.Status, &n.LastError, &checked, &facts, &created,
			&clusterID, &n.K3sRole, &n.K3sStatus, &n.K3sVersion, &n.AuthMethod, &n.AuthSecret, &n.Cloud, &n.PublicHost); err != nil {
			return nil, err
		}
		if checked.Valid {
			t := time.Unix(checked.Int64, 0)
			n.LastCheckedAt = &t
		}
		if err := json.Unmarshal([]byte(facts), &n.Facts); err != nil {
			return nil, err
		}
		n.CreatedAt = time.Unix(created, 0)
		if clusterID.Valid {
			n.ClusterID = &clusterID.Int64
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

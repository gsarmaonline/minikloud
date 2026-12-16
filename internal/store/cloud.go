package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// JobCloudProvision is the job that creates cloud servers for a cluster and
// installs k3s on them.
const JobCloudProvision = "cloud-provision"

// CloudAccount is an API token for a cloud provider.
type CloudAccount struct {
	ID       int64
	Name     string
	Provider string
	Token    []byte // sealed
	// ReadOnly accounts are never used to create, change or delete anything.
	ReadOnly  bool
	CreatedAt time.Time
}

// CloudServer ties a node to the server created for it at a provider.
type CloudServer struct {
	NodeID     int64
	AccountID  int64
	ProviderID string
	// Location is where the server was created.
	Location string
	// Driver is how the server is managed: "native" or "terraform".
	Driver string
	// Size is the kind of server it was created as.
	Size string
}

func (s *Store) CreateCloudAccount(ctx context.Context, name, provider string, sealedToken []byte, readOnly bool) (CloudAccount, error) {
	now := time.Now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO cloud_accounts (name, provider, token, read_only, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, provider, sealedToken, readOnly, now.Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return CloudAccount{}, ErrConflict
		}
		return CloudAccount{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return CloudAccount{}, err
	}
	return CloudAccount{ID: id, Name: name, Provider: provider, Token: sealedToken, ReadOnly: readOnly, CreatedAt: now}, nil
}

func (s *Store) CloudAccount(ctx context.Context, id int64) (CloudAccount, error) {
	var a CloudAccount
	var created int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, provider, token, read_only, created_at FROM cloud_accounts WHERE id = ?`, id).
		Scan(&a.ID, &a.Name, &a.Provider, &a.Token, &a.ReadOnly, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return CloudAccount{}, ErrNotFound
	}
	a.CreatedAt = time.Unix(created, 0)
	return a, err
}

func (s *Store) ListCloudAccounts(ctx context.Context) ([]CloudAccount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, provider, token, read_only, created_at FROM cloud_accounts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CloudAccount
	for rows.Next() {
		var a CloudAccount
		var created int64
		if err := rows.Scan(&a.ID, &a.Name, &a.Provider, &a.Token, &a.ReadOnly, &created); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(created, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetCloudAccountReadOnly turns read-only on or off for an account.
func (s *Store) SetCloudAccountReadOnly(ctx context.Context, id int64, on bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE cloud_accounts SET read_only = ? WHERE id = ?`, on, id)
	return affected(res, err)
}

// DeleteCloudAccount removes an account no server depends on.
func (s *Store) DeleteCloudAccount(ctx context.Context, id int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cloud_servers WHERE account_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return &Precondition{Msg: "servers created with this account still exist: destroy them first, or minikloud cannot delete them"}
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM cloud_accounts WHERE id = ?`, id)
	return affected(res, err)
}

func driverOrNative(d string) string {
	if d == "" {
		return "native"
	}
	return d
}

// AddCloudServer records the server created for a node.
func (s *Store) AddCloudServer(ctx context.Context, c CloudServer) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO cloud_servers (node_id, account_id, provider_id, location, driver, size) VALUES (?, ?, ?, ?, ?, ?)`,
		c.NodeID, c.AccountID, c.ProviderID, c.Location, driverOrNative(c.Driver), c.Size)
	return err
}

// CloudServerOf returns the cloud server of a node, or ErrNotFound when the
// node is not one minikloud created.
func (s *Store) CloudServerOf(ctx context.Context, nodeID int64) (CloudServer, error) {
	var c CloudServer
	err := s.db.QueryRowContext(ctx,
		`SELECT node_id, account_id, provider_id, location, driver, size FROM cloud_servers WHERE node_id = ?`, nodeID).
		Scan(&c.NodeID, &c.AccountID, &c.ProviderID, &c.Location, &c.Driver, &c.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return CloudServer{}, ErrNotFound
	}
	return c, err
}

// CloudNodesOf returns the nodes of a cluster that are cloud servers.
func (s *Store) CloudNodesOf(ctx context.Context, clusterID int64) ([]Node, error) {
	all, err := s.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	var out []Node
	for _, n := range all {
		if n.ClusterID == nil || *n.ClusterID != clusterID {
			continue
		}
		if _, err := s.CloudServerOf(ctx, n.ID); err == nil {
			out = append(out, n)
		}
	}
	return out, nil
}

// StartClusterJob creates a job of a kind for a cluster. Only one job runs per
// cluster at a time, so a provision never overlaps a deploy or an apply.
func (s *Store) StartClusterJob(ctx context.Context, clusterID int64, kind string) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	if _, err := scanCluster(tx.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, clusterID)); err != nil {
		return Job{}, err
	}
	var running int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE cluster_id = ? AND status = ?`, clusterID, JobRunning).Scan(&running); err != nil {
		return Job{}, err
	}
	if running > 0 {
		return Job{}, ErrPlatformBusy
	}
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (cluster_id, kind, status, started_at) VALUES (?, ?, ?, ?)`, clusterID, kind, JobRunning, now)
	if err != nil {
		return Job{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Job{}, err
	}
	if err := tx.Commit(); err != nil {
		return Job{}, err
	}
	return Job{ID: id, ClusterID: &clusterID, Kind: kind, Status: JobRunning, StartedAt: time.Unix(now, 0)}, nil
}

// ForgetNode deletes a node whatever k3s state it was in: its machine is gone.
// A cluster whose server it was has no server afterwards, and no kubeconfig.
func (s *Store) ForgetNode(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`UPDATE clusters SET server_node_id = NULL, kubeconfig = '' WHERE server_node_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	if err := affected(res, err); err != nil {
		return err
	}
	return tx.Commit()
}

// ClusterAppCount is the number of apps deployed to a cluster.
func (s *Store) ClusterAppCount(ctx context.Context, clusterID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM apps WHERE cluster_id = ?`, clusterID).Scan(&n)
	return n, err
}

// SetCloudServerDriver changes how a server is managed, and records what it is
// (the provider's own answer, which a server made long ago may lack).
func (s *Store) SetCloudServerDriver(ctx context.Context, nodeID int64, driver, size string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE cloud_servers SET driver = ?, size = CASE WHEN ? != '' THEN ? ELSE size END WHERE node_id = ?`,
		driverOrNative(driver), size, size, nodeID)
	return affected(res, err)
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Cluster is a k3s cluster: a named group of nodes. Within a cluster, the
// first node to get k3s becomes the server and the rest join as agents.
type Cluster struct {
	ID   int64
	Name string
	// Kind is how the cluster is reached; see the Kind constants.
	Kind         string
	Token        string // k3s join token (secret)
	Kubeconfig   string // admin kubeconfig (secret); empty until the server is installed
	ServerNodeID *int64
	CreatedAt    time.Time
	// PlatformBundle is the bundle version last applied completely.
	PlatformBundle string
	// ACMEEmail turns on TLS for app domains; ACMEStaging uses the Let's
	// Encrypt staging service, whose certificates browsers do not trust.
	ACMEEmail   string
	ACMEStaging bool
	// Offsite is the sealed offsite backup target; empty when there is none.
	Offsite []byte
	// AlertURL is the sealed webhook alerts are sent to; empty when off.
	AlertURL []byte
	// Issuer is the ClusterIssuer a kubeconfig cluster requests certificates
	// from; empty means no TLS. A k3s cluster uses ACMEEmail and the issuer
	// minikloud installs.
	Issuer string
	// Tailscale: the servers of the cluster are on the tailnet, and reached
	// there. It is chosen when the first servers are made.
	Tailscale bool
}

// Reachable is true once minikloud has a way to run commands on the cluster.
func (c Cluster) Reachable() bool {
	switch c.Kind {
	case KindKubeconfig:
		return c.Kubeconfig != ""
	default:
		return c.ServerNodeID != nil
	}
}

// Cluster kinds.
const (
	// KindK3s is a cluster minikloud builds: k3s on SSH nodes.
	KindK3s = "k3s"
	// KindKubeconfig is a cluster that already exists, reached with a
	// kubeconfig. minikloud installs nothing on it and manages no nodes.
	KindKubeconfig = "kubeconfig"
)

// Job statuses.
const (
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobFailed    = "failed"
)

type Job struct {
	ID         int64
	NodeID     *int64
	ClusterID  *int64
	AppID      *int64
	Kind       string
	Status     string
	Log        string
	Error      string
	StartedAt  time.Time
	FinishedAt *time.Time
}

var (
	ErrBusy         = errors.New("another operation is in progress on this node")
	ErrNoCluster    = errors.New("add the node to a cluster first")
	ErrClusterInUse = errors.New("uninstall k3s from every node in the cluster first")
)

// Precondition is a request that conflicts with the current state; the
// message is safe to show to the user.
type Precondition struct{ Msg string }

func (p *Precondition) Error() string { return p.Msg }

const clusterColumns = `id, name, kind, token, kubeconfig, server_node_id, created_at, platform_bundle, acme_email, acme_staging, offsite, alert_url, issuer, tailscale`

func scanCluster(row interface{ Scan(...any) error }) (Cluster, error) {
	var c Cluster
	var server sql.NullInt64
	var created, staging, tailscale int64
	if err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.Token, &c.Kubeconfig, &server, &created, &c.PlatformBundle, &c.ACMEEmail, &staging, &c.Offsite, &c.AlertURL, &c.Issuer, &tailscale); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Cluster{}, ErrNotFound
		}
		return Cluster{}, err
	}
	if server.Valid {
		c.ServerNodeID = &server.Int64
	}
	c.CreatedAt = time.Unix(created, 0)
	c.ACMEStaging = staging != 0
	c.Tailscale = tailscale != 0
	return c, nil
}

func (s *Store) CreateCluster(ctx context.Context, name, token string) (Cluster, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO clusters (name, token, created_at) VALUES (?, ?, ?)`, name, token, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Cluster{}, ErrConflict
		}
		return Cluster{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Cluster{}, err
	}
	return s.Cluster(ctx, id)
}

// CreateKubeconfigCluster registers a cluster that exists. The kubeconfig is
// sealed by the caller.
func (s *Store) CreateKubeconfigCluster(ctx context.Context, name, sealedKubeconfig string) (Cluster, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO clusters (name, kind, token, kubeconfig, created_at) VALUES (?, ?, '', ?, ?)`,
		name, KindKubeconfig, sealedKubeconfig, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Cluster{}, ErrConflict
		}
		return Cluster{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Cluster{}, err
	}
	return s.Cluster(ctx, id)
}

// SetClusterTailscale records that the cluster's servers are on the tailnet.
func (s *Store) SetClusterTailscale(ctx context.Context, clusterID int64, on bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE clusters SET tailscale = ? WHERE id = ?`, on, clusterID)
	return affected(res, err)
}

// SetClusterIssuer sets the ClusterIssuer of a kubeconfig cluster.
func (s *Store) SetClusterIssuer(ctx context.Context, clusterID int64, issuer string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE clusters SET issuer = ? WHERE id = ?`, issuer, clusterID)
	return affected(res, err)
}

func (s *Store) Cluster(ctx context.Context, id int64) (Cluster, error) {
	return scanCluster(s.db.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, id))
}

func (s *Store) ListClusters(ctx context.Context) ([]Cluster, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+clusterColumns+` FROM clusters ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cluster
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteCluster removes a cluster whose nodes have no k3s, and releases its
// nodes.
func (s *Store) DeleteCluster(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := scanCluster(tx.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, id)); err != nil {
		return err
	}
	var busy int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM nodes WHERE cluster_id = ? AND k3s_status != 'none'`, id).Scan(&busy); err != nil {
		return err
	}
	if busy > 0 {
		return ErrClusterInUse
	}
	var apps int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM apps WHERE cluster_id = ?`, id).Scan(&apps); err != nil {
		return err
	}
	if apps > 0 {
		return &Precondition{Msg: "delete the apps of this cluster first"}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET cluster_id = NULL WHERE cluster_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM clusters WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetNodeCluster moves a node into a cluster, or out of any cluster when
// clusterID is nil. Only nodes without k3s can move.
func (s *Store) SetNodeCluster(ctx context.Context, nodeID int64, clusterID *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var status string
	if err := tx.QueryRowContext(ctx, `SELECT k3s_status FROM nodes WHERE id = ?`, nodeID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status != K3sNone {
		return &Precondition{"uninstall k3s from this node before moving it to another cluster"}
	}
	if clusterID != nil {
		c, err := scanCluster(tx.QueryRowContext(ctx, `SELECT `+clusterColumns+` FROM clusters WHERE id = ?`, *clusterID))
		if err != nil {
			return err
		}
		if c.Kind != KindK3s {
			return &Precondition{"this cluster already exists and has no nodes of minikloud's: a machine can only join a cluster that minikloud builds"}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET cluster_id = ? WHERE id = ?`, clusterID, nodeID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetClusterKubeconfig(ctx context.Context, clusterID int64, kubeconfig string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE clusters SET kubeconfig = ? WHERE id = ?`, kubeconfig, clusterID)
	return err
}

// StartK3sInstall atomically decides the node's role in its cluster, marks
// it installing, and creates the job. The first node of a cluster to be
// installed becomes its server; later nodes become agents.
func (s *Store) StartK3sInstall(ctx context.Context, nodeID int64) (Job, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, "", err
	}
	defer tx.Rollback()

	var status string
	var clusterID sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT k3s_status, cluster_id FROM nodes WHERE id = ?`, nodeID).Scan(&status, &clusterID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Job{}, "", ErrNotFound
		}
		return Job{}, "", err
	}
	if !clusterID.Valid {
		return Job{}, "", ErrNoCluster
	}
	if status != K3sNone && status != K3sFailed {
		return Job{}, "", ErrBusy
	}

	var server sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT server_node_id FROM clusters WHERE id = ?`, clusterID.Int64).Scan(&server); err != nil {
		return Job{}, "", err
	}
	role := K3sAgent
	switch {
	case !server.Valid:
		role = K3sServer
		if _, err := tx.ExecContext(ctx, `UPDATE clusters SET server_node_id = ? WHERE id = ?`, nodeID, clusterID.Int64); err != nil {
			return Job{}, "", err
		}
	case server.Int64 == nodeID:
		role = K3sServer // retrying a failed server install
	default:
		var serverStatus string
		if err := tx.QueryRowContext(ctx, `SELECT k3s_status FROM nodes WHERE id = ?`, server.Int64).Scan(&serverStatus); err != nil {
			return Job{}, "", err
		}
		if serverStatus != K3sInstalled {
			return Job{}, "", &Precondition{"the cluster's server node is not installed yet; install it first"}
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE nodes SET k3s_role = ?, k3s_status = ? WHERE id = ?`, role, K3sInstalling, nodeID); err != nil {
		return Job{}, "", err
	}
	job, err := insertJob(ctx, tx, nodeID, "k3s-install")
	if err != nil {
		return Job{}, "", err
	}
	return job, role, tx.Commit()
}

// StartK3sUninstall marks the node uninstalling and creates the job. A
// server can only be uninstalled when no agents remain in its cluster.
func (s *Store) StartK3sUninstall(ctx context.Context, nodeID int64) (Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()

	var status, role string
	var clusterID sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT k3s_status, k3s_role, cluster_id FROM nodes WHERE id = ?`, nodeID).
		Scan(&status, &role, &clusterID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Job{}, ErrNotFound
		}
		return Job{}, err
	}
	if status != K3sInstalled && status != K3sFailed {
		return Job{}, ErrBusy
	}
	if role == K3sServer && clusterID.Valid {
		var agents int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM nodes WHERE cluster_id = ? AND id != ? AND k3s_status != 'none'`,
			clusterID.Int64, nodeID).Scan(&agents); err != nil {
			return Job{}, err
		}
		if agents > 0 {
			return Job{}, &Precondition{"uninstall k3s from the cluster's agent nodes before the server"}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET k3s_status = ? WHERE id = ?`, K3sUninstalling, nodeID); err != nil {
		return Job{}, err
	}
	job, err := insertJob(ctx, tx, nodeID, "k3s-uninstall")
	if err != nil {
		return Job{}, err
	}
	return job, tx.Commit()
}

// FinishK3sUninstall clears the node's k3s state. If it was its cluster's
// server, the cluster forgets its server and kubeconfig so a new server can
// be installed.
func (s *Store) FinishK3sUninstall(ctx context.Context, nodeID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`UPDATE clusters SET server_node_id = NULL, kubeconfig = '' WHERE server_node_id = ?`, nodeID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE nodes SET k3s_role = '', k3s_status = 'none', k3s_version = '' WHERE id = ?`, nodeID); err != nil {
		return err
	}
	return tx.Commit()
}

func insertJob(ctx context.Context, tx *sql.Tx, nodeID int64, kind string) (Job, error) {
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (node_id, kind, status, started_at) VALUES (?, ?, ?, ?)`,
		nodeID, kind, JobRunning, now)
	if err != nil {
		return Job{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Job{}, err
	}
	return Job{ID: id, NodeID: &nodeID, Kind: kind, Status: JobRunning, StartedAt: time.Unix(now, 0)}, nil
}

// SetNodeK3s records the k3s state of a node.
func (s *Store) SetNodeK3s(ctx context.Context, nodeID int64, role, status, version string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET k3s_role = ?, k3s_status = ?, k3s_version = ? WHERE id = ?`,
		role, status, version, nodeID)
	return err
}

func (s *Store) AppendJobLog(ctx context.Context, id int64, text string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET log = log || ? WHERE id = ?`, text, id)
	return err
}

func (s *Store) FinishJob(ctx context.Context, id int64, jobErr error) error {
	status, msg := JobSucceeded, ""
	if jobErr != nil {
		status, msg = JobFailed, jobErr.Error()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, error = ?, finished_at = ? WHERE id = ?`,
		status, msg, time.Now().Unix(), id)
	return err
}

// FailInterruptedJobs marks jobs left running by a previous process as
// failed, and marks the matching nodes failed.
func (s *Store) FailInterruptedJobs(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = 'failed', error = 'interrupted: minikloud restarted', finished_at = ?
		  WHERE status = 'running'`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET k3s_status = 'failed' WHERE k3s_status IN ('installing', 'uninstalling')`)
	return err
}

func (s *Store) Job(ctx context.Context, id int64) (Job, error) {
	var j Job
	var nodeID, clusterID, appID, finished sql.NullInt64
	var started int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, node_id, cluster_id, app_id, kind, status, log, error, started_at, finished_at FROM jobs WHERE id = ?`, id).
		Scan(&j.ID, &nodeID, &clusterID, &appID, &j.Kind, &j.Status, &j.Log, &j.Error, &started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	if nodeID.Valid {
		j.NodeID = &nodeID.Int64
	}
	if clusterID.Valid {
		j.ClusterID = &clusterID.Int64
	}
	if appID.Valid {
		j.AppID = &appID.Int64
	}
	j.StartedAt = time.Unix(started, 0)
	if finished.Valid {
		t := time.Unix(finished.Int64, 0)
		j.FinishedAt = &t
	}
	return j, nil
}

// LatestJobIDs maps node id to its most recent job id.
func (s *Store) LatestJobIDs(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, MAX(id) FROM jobs WHERE node_id IS NOT NULL GROUP BY node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var n, j int64
		if err := rows.Scan(&n, &j); err != nil {
			return nil, err
		}
		out[n] = j
	}
	return out, rows.Err()
}

// SetClusterTLS sets the Let's Encrypt contact of a cluster. An empty email
// turns TLS off. Nothing changes on the cluster until the platform is
// applied.
func (s *Store) SetClusterTLS(ctx context.Context, clusterID int64, email string, staging bool) error {
	flag := 0
	if staging {
		flag = 1
	}
	res, err := s.db.ExecContext(ctx, `UPDATE clusters SET acme_email = ?, acme_staging = ? WHERE id = ?`, email, flag, clusterID)
	return affected(res, err)
}

// SetClusterOffsite stores the sealed offsite backup target of a cluster.
// Empty clears it. Nothing changes on the cluster until its apps are
// deployed again.
func (s *Store) SetClusterOffsite(ctx context.Context, clusterID int64, sealed []byte) error {
	if sealed == nil {
		sealed = []byte{}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE clusters SET offsite = ? WHERE id = ?`, sealed, clusterID)
	return affected(res, err)
}

// SetClusterAlertURL stores the sealed alert webhook of a cluster. Empty
// turns alerts off.
func (s *Store) SetClusterAlertURL(ctx context.Context, clusterID int64, sealed []byte) error {
	if sealed == nil {
		sealed = []byte{}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE clusters SET alert_url = ? WHERE id = ?`, sealed, clusterID)
	return affected(res, err)
}

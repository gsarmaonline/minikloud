package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// How an imported object was when it was last looked at.
const (
	ImportOK      = "ok"
	ImportMissing = "missing" // it is no longer in the account
	ImportError   = "error"   // it could not be looked at
)

// ImportNode is a node of an imported cluster.
type ImportNode struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	Version      string `json:"version"`
	InstanceType string `json:"instance_type"`
	Zone         string `json:"zone"`
	Group        string `json:"group"`
	IP           string `json:"ip"`
	CPU          string `json:"cpu"`
	Memory       string `json:"memory"`
}

// CloudImport is something in a cloud account that was imported to be shown.
type CloudImport struct {
	ID         int64
	AccountID  int64
	Account    string // the account's name
	Kind       string
	ExternalID string
	Name       string
	Region     string
	Tags       map[string]string
	Details    map[string]string
	Nodes      []ImportNode // of a cluster
	Status     string
	Message    string
	ImportedAt time.Time
	SyncedAt   time.Time
}

func jsonNodes(n []ImportNode) string {
	if len(n) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(n)
	return string(b)
}

func jsonMap(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// SaveCloudImport records an import, or what was last seen of one.
func (s *Store) SaveCloudImport(ctx context.Context, c CloudImport) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO cloud_imports (account_id, kind, external_id, name, region, tags, details, nodes, status, message, imported_at, synced_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (account_id, kind, external_id) DO UPDATE SET
		   name = excluded.name, region = excluded.region, tags = excluded.tags, details = excluded.details, nodes = excluded.nodes,
		   status = excluded.status, message = excluded.message, synced_at = excluded.synced_at`,
		c.AccountID, c.Kind, c.ExternalID, c.Name, c.Region, jsonMap(c.Tags), jsonMap(c.Details), jsonNodes(c.Nodes), c.Status, c.Message, now, now)
	return err
}

// UpdateCloudImport records what was seen of an import that exists. One that
// was forgotten in the meantime stays forgotten.
func (s *Store) UpdateCloudImport(ctx context.Context, c CloudImport) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE cloud_imports SET name = ?, region = ?, tags = ?, details = ?, nodes = ?, status = ?, message = ?, synced_at = ? WHERE id = ?`,
		c.Name, c.Region, jsonMap(c.Tags), jsonMap(c.Details), jsonNodes(c.Nodes), c.Status, c.Message, time.Now().Unix(), c.ID)
	return err
}

// CloudImports lists the imports of a kind.
func (s *Store) CloudImports(ctx context.Context, kind string) ([]CloudImport, error) {
	return s.cloudImports(ctx, `i.kind = ?`, kind)
}

// CloudImport is one import.
func (s *Store) CloudImport(ctx context.Context, id int64) (CloudImport, error) {
	out, err := s.cloudImports(ctx, `i.id = ?`, id)
	if err != nil {
		return CloudImport{}, err
	}
	if len(out) == 0 {
		return CloudImport{}, ErrNotFound
	}
	return out[0], nil
}

func (s *Store) cloudImports(ctx context.Context, where string, arg any) ([]CloudImport, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT i.id, i.account_id, a.name, i.kind, i.external_id, i.name, i.region, i.tags, i.details, i.nodes, i.status, i.message, i.imported_at, i.synced_at
		   FROM cloud_imports i JOIN cloud_accounts a ON a.id = i.account_id
		  WHERE `+where+` ORDER BY i.name, a.name`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CloudImport
	for rows.Next() {
		var c CloudImport
		var tags, details, nodes string
		var imported, synced int64
		if err := rows.Scan(&c.ID, &c.AccountID, &c.Account, &c.Kind, &c.ExternalID, &c.Name, &c.Region, &tags, &details, &nodes, &c.Status, &c.Message, &imported, &synced); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(tags), &c.Tags), json.Unmarshal([]byte(details), &c.Details), json.Unmarshal([]byte(nodes), &c.Nodes)); err != nil {
			return nil, err
		}
		c.ImportedAt, c.SyncedAt = time.Unix(imported, 0), time.Unix(synced, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ForgetCloudImport removes an import from minikloud.
func (s *Store) ForgetCloudImport(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM cloud_imports WHERE id = ?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return affected(res, err)
}

// CloudServerIDs are the provider's ids of the servers minikloud made in an account.
func (s *Store) CloudServerIDs(ctx context.Context, accountID int64) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider_id FROM cloud_servers WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

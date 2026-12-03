// Package store persists scans and discovered resources in SQLite.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"minikloud/internal/access"
	"minikloud/internal/inventory"
)

//go:embed schema.sql
var schema string

// ErrNotFound is returned when a scan or resource does not exist.
var ErrNotFound = errors.New("not found")

type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the SQLite database at path and applies the
// schema. Use ":memory:" for an ephemeral database.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer; a single connection also keeps ":memory:"
	// databases from being split across connections.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func millis(t time.Time) int64 { return t.UnixMilli() }

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func fromNullMillis(ms sql.NullInt64) *time.Time {
	if !ms.Valid {
		return nil
	}
	t := fromMillis(ms.Int64)
	return &t
}

// ---- scans ----

const (
	ScanRunning   = "running"
	ScanSucceeded = "succeeded"
	ScanPartial   = "partial"
	ScanFailed    = "failed"
)

type Scan struct {
	ID            int64                      `json:"id"`
	Trigger       string                     `json:"trigger"`
	Status        string                     `json:"status"`
	AccountID     string                     `json:"accountId"`
	StartedAt     time.Time                  `json:"startedAt"`
	FinishedAt    *time.Time                 `json:"finishedAt,omitempty"`
	ResourceCount int                        `json:"resourceCount"`
	Errors        []inventory.CollectorError `json:"errors"`
	Error         string                     `json:"error,omitempty"`
}

const scanColumns = `id, trigger, status, account_id, started_at, finished_at, resource_count, errors, error`

func scanScan(row interface{ Scan(...any) error }) (Scan, error) {
	var (
		sc         Scan
		started    int64
		finished   sql.NullInt64
		errorsJSON string
	)
	err := row.Scan(&sc.ID, &sc.Trigger, &sc.Status, &sc.AccountID, &started, &finished,
		&sc.ResourceCount, &errorsJSON, &sc.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return sc, ErrNotFound
	}
	if err != nil {
		return sc, err
	}
	sc.StartedAt = fromMillis(started)
	sc.FinishedAt = fromNullMillis(finished)
	if err := json.Unmarshal([]byte(errorsJSON), &sc.Errors); err != nil {
		return sc, err
	}
	return sc, nil
}

func (s *Store) CreateScan(ctx context.Context, trigger string, now time.Time) (Scan, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO scans (trigger, status, started_at) VALUES (?, ?, ?)`,
		trigger, ScanRunning, millis(now))
	if err != nil {
		return Scan{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Scan{}, err
	}
	return s.GetScan(ctx, id)
}

// FinishScan records the outcome of a scan.
func (s *Store) FinishScan(ctx context.Context, id int64, status, accountID string, count int,
	collectorErrors []inventory.CollectorError, scanErr string, now time.Time) error {
	if collectorErrors == nil {
		collectorErrors = []inventory.CollectorError{}
	}
	errorsJSON, err := json.Marshal(collectorErrors)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE scans SET status = ?, account_id = ?, resource_count = ?, errors = ?, error = ?, finished_at = ?
		WHERE id = ?`,
		status, accountID, count, string(errorsJSON), scanErr, millis(now), id)
	return err
}

// FailRunningScans marks scans left "running" by a previous process as failed.
func (s *Store) FailRunningScans(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE scans SET status = ?, error = 'interrupted', finished_at = ? WHERE status = ?`,
		ScanFailed, millis(now), ScanRunning)
	return err
}

func (s *Store) GetScan(ctx context.Context, id int64) (Scan, error) {
	return scanScan(s.db.QueryRowContext(ctx, `SELECT `+scanColumns+` FROM scans WHERE id = ?`, id))
}

func (s *Store) ListScans(ctx context.Context, limit int) ([]Scan, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+scanColumns+` FROM scans ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	scans := []Scan{}
	for rows.Next() {
		sc, err := scanScan(rows)
		if err != nil {
			return nil, err
		}
		scans = append(scans, sc)
	}
	return scans, rows.Err()
}

// LastFinishedScan returns the most recent scan that is not running.
func (s *Store) LastFinishedScan(ctx context.Context) (Scan, error) {
	return scanScan(s.db.QueryRowContext(ctx,
		`SELECT `+scanColumns+` FROM scans WHERE status != ? ORDER BY id DESC LIMIT 1`, ScanRunning))
}

// ---- resources ----

// SaveResult upserts the scanned resources and marks resources deleted when
// their collector succeeded in this scan but no longer reported them.
func (s *Store) SaveResult(ctx context.Context, scanID int64, result inventory.ScanResult, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	upsert, err := tx.PrepareContext(ctx, `
		INSERT INTO resources (arn, account_id, region, service, type, resource_id, name, state, tags, data,
			collector, collector_region, first_seen, last_seen, deleted_at, last_scan_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)
		ON CONFLICT (arn) DO UPDATE SET
			account_id = excluded.account_id, region = excluded.region, service = excluded.service,
			type = excluded.type, resource_id = excluded.resource_id, name = excluded.name,
			state = excluded.state, tags = excluded.tags, data = excluded.data,
			collector = excluded.collector, collector_region = excluded.collector_region,
			last_seen = excluded.last_seen, deleted_at = NULL, last_scan_id = excluded.last_scan_id`)
	if err != nil {
		return err
	}
	defer upsert.Close()
	clearRels, err := tx.PrepareContext(ctx, `DELETE FROM relationships WHERE source_arn = ?`)
	if err != nil {
		return err
	}
	defer clearRels.Close()
	insertRel, err := tx.PrepareContext(ctx,
		`INSERT OR IGNORE INTO relationships (source_arn, target_arn, kind) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insertRel.Close()

	ts := millis(now)
	for _, r := range result.Resources {
		tags, err := json.Marshal(nonNilTags(r.Tags))
		if err != nil {
			return err
		}
		data := r.Data
		if len(data) == 0 {
			data = json.RawMessage("{}")
		}
		if _, err := upsert.ExecContext(ctx, r.ARN, r.AccountID, r.Region, r.Service, r.Type,
			r.ResourceID, r.Name, r.State, string(tags), string(data),
			r.Collector, r.CollectorRegion, ts, ts, scanID); err != nil {
			return fmt.Errorf("upsert %s: %w", r.ARN, err)
		}
		if _, err := clearRels.ExecContext(ctx, r.ARN); err != nil {
			return err
		}
		for _, rel := range r.Relations {
			if _, err := insertRel.ExecContext(ctx, r.ARN, rel.Target, rel.Kind); err != nil {
				return err
			}
		}
	}

	for _, key := range result.Succeeded {
		if _, err := tx.ExecContext(ctx, `
			UPDATE resources SET deleted_at = ?
			WHERE account_id = ? AND collector = ? AND collector_region = ?
			  AND deleted_at IS NULL AND last_scan_id != ?`,
			ts, result.AccountID, key.Collector, key.Region, scanID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nonNilTags(t map[string]string) map[string]string {
	if t == nil {
		return map[string]string{}
	}
	return t
}

// ResourceFilter narrows ListResources. Empty fields match everything.
type ResourceFilter struct {
	Regions        []string
	Types          []string
	Query          string
	IncludeDeleted bool
	Limit          int
	Offset         int
}

func (f ResourceFilter) where() (string, []any) {
	var (
		clauses []string
		args    []any
	)
	if !f.IncludeDeleted {
		clauses = append(clauses, "deleted_at IS NULL")
	}
	if len(f.Regions) > 0 {
		clauses = append(clauses, "region IN ("+placeholders(len(f.Regions))+")")
		for _, r := range f.Regions {
			args = append(args, r)
		}
	}
	if len(f.Types) > 0 {
		clauses = append(clauses, "type IN ("+placeholders(len(f.Types))+")")
		for _, t := range f.Types {
			args = append(args, t)
		}
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		clauses = append(clauses,
			`(name LIKE ? ESCAPE '\' OR resource_id LIKE ? ESCAPE '\' OR arn LIKE ? ESCAPE '\' OR tags LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

const resourceColumns = `arn, account_id, region, service, type, resource_id, name, state, tags,
	collector, collector_region, first_seen, last_seen, deleted_at`

func scanResource(row interface{ Scan(...any) error }, extra ...any) (inventory.Resource, error) {
	var (
		r         inventory.Resource
		tags      string
		first     int64
		last      int64
		deletedAt sql.NullInt64
	)
	dest := append([]any{&r.ARN, &r.AccountID, &r.Region, &r.Service, &r.Type, &r.ResourceID,
		&r.Name, &r.State, &tags, &r.Collector, &r.CollectorRegion, &first, &last, &deletedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return r, ErrNotFound
		}
		return r, err
	}
	if err := json.Unmarshal([]byte(tags), &r.Tags); err != nil {
		return r, err
	}
	r.FirstSeen = fromMillis(first)
	r.LastSeen = fromMillis(last)
	r.DeletedAt = fromNullMillis(deletedAt)
	return r, nil
}

// ListResources returns a page of resources (without raw data) and the total
// number of matches.
func (s *Store) ListResources(ctx context.Context, f ResourceFilter) ([]inventory.Resource, int, error) {
	where, args := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM resources`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = -1 // SQLite: no limit
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+resourceColumns+` FROM resources`+where+` ORDER BY type, region, name LIMIT ? OFFSET ?`,
		append(args, limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []inventory.Resource{}
	for rows.Next() {
		r, err := scanResource(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// Related is a resource linked to another by a relationship.
type Related struct {
	Direction string `json:"direction"` // out: this resource -> other; in: other -> this resource
	Kind      string `json:"kind"`
	ARN       string `json:"arn"`
	Type      string `json:"type,omitempty"`
	Name      string `json:"name,omitempty"`
	// Known is false when the other end has not been discovered (e.g. it is
	// outside the scanned resource types).
	Known bool `json:"known"`
}

type ResourceDetail struct {
	inventory.Resource
	Related []Related `json:"related"`
}

func (s *Store) GetResource(ctx context.Context, arn string) (ResourceDetail, error) {
	var data string
	r, err := scanResource(s.db.QueryRowContext(ctx,
		`SELECT `+resourceColumns+`, data FROM resources WHERE arn = ?`, arn), &data)
	if err != nil {
		return ResourceDetail{}, err
	}
	r.Data = json.RawMessage(data)

	rows, err := s.db.QueryContext(ctx, `
		SELECT 'out', rel.kind, rel.target_arn, COALESCE(o.type, ''), COALESCE(o.name, ''), o.arn IS NOT NULL
		FROM relationships rel LEFT JOIN resources o ON o.arn = rel.target_arn
		WHERE rel.source_arn = ?
		UNION ALL
		SELECT 'in', rel.kind, rel.source_arn, o.type, o.name, 1
		FROM relationships rel JOIN resources o ON o.arn = rel.source_arn AND o.deleted_at IS NULL
		WHERE rel.target_arn = ?
		ORDER BY 1, 2, 5`, arn, arn)
	if err != nil {
		return ResourceDetail{}, err
	}
	defer rows.Close()
	detail := ResourceDetail{Resource: r, Related: []Related{}}
	for rows.Next() {
		var rel Related
		if err := rows.Scan(&rel.Direction, &rel.Kind, &rel.ARN, &rel.Type, &rel.Name, &rel.Known); err != nil {
			return ResourceDetail{}, err
		}
		detail.Related = append(detail.Related, rel)
	}
	return detail, rows.Err()
}

// Count is a facet count for a type or region.
type Count struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type Stats struct {
	Total    int     `json:"total"`
	ByType   []Count `json:"byType"`
	ByRegion []Count `json:"byRegion"`
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	st := Stats{ByType: []Count{}, ByRegion: []Count{}}
	for _, q := range []struct {
		col string
		out *[]Count
	}{{"type", &st.ByType}, {"region", &st.ByRegion}} {
		rows, err := s.db.QueryContext(ctx, `SELECT `+q.col+`, COUNT(*) FROM resources
			WHERE deleted_at IS NULL GROUP BY 1 ORDER BY 2 DESC, 1`)
		if err != nil {
			return st, err
		}
		for rows.Next() {
			var c Count
			if err := rows.Scan(&c.Key, &c.Count); err != nil {
				rows.Close()
				return st, err
			}
			*q.out = append(*q.out, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return st, err
		}
	}
	for _, c := range st.ByType {
		st.Total += c.Count
	}
	return st, nil
}

type Edge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
}

type Graph struct {
	Nodes []inventory.Resource `json:"nodes"`
	Edges []Edge               `json:"edges"`
}

// Graph returns live resources matching the filter and the relationships
// between them. Edges to resources outside the result are dropped.
func (s *Store) Graph(ctx context.Context, f ResourceFilter) (Graph, error) {
	f.IncludeDeleted = false
	f.Limit, f.Offset = 0, 0
	nodes, _, err := s.ListResources(ctx, f)
	if err != nil {
		return Graph{}, err
	}
	where, args := f.where()
	rows, err := s.db.QueryContext(ctx, `
		WITH sel AS (SELECT arn FROM resources`+where+`)
		SELECT rel.source_arn, rel.target_arn, rel.kind FROM relationships rel
		WHERE rel.source_arn IN (SELECT arn FROM sel) AND rel.target_arn IN (SELECT arn FROM sel)
		ORDER BY 1, 2, 3`, args...)
	if err != nil {
		return Graph{}, err
	}
	defer rows.Close()
	g := Graph{Nodes: nodes, Edges: []Edge{}}
	for rows.Next() {
		var e Edge
		if err := rows.Scan(&e.Source, &e.Target, &e.Kind); err != nil {
			return Graph{}, err
		}
		g.Edges = append(g.Edges, e)
	}
	return g, rows.Err()
}

// RDSAccess reports which instances and clusters can reach each RDS instance,
// based on security-group rules and subnet CIDRs stored from the last scan.
func (s *Store) RDSAccess(ctx context.Context) ([]access.Database, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT arn, name, type, region, resource_id, data FROM resources
		WHERE deleted_at IS NULL AND type IN (?, ?, ?, ?, ?)`,
		inventory.TypeSecurityGroup, inventory.TypeSubnet, inventory.TypeInstance,
		inventory.TypeEKSCluster, inventory.TypeDBInstance)
	if err != nil {
		return nil, err
	}
	var records []access.Record
	var scanErr error
	for rows.Next() {
		var r access.Record
		var data string
		if scanErr = rows.Scan(&r.ARN, &r.Name, &r.Type, &r.Region, &r.ID, &data); scanErr != nil {
			break
		}
		r.Data = json.RawMessage(data)
		records = append(records, r)
	}
	if scanErr == nil {
		scanErr = rows.Err()
	}
	rows.Close()
	if scanErr != nil {
		return nil, scanErr
	}

	relRows, err := s.db.QueryContext(ctx, `
		SELECT source_arn, target_arn, kind FROM relationships
		WHERE kind IN (?, ?)`, inventory.RelSecurityGroup, inventory.RelInSubnet)
	if err != nil {
		return nil, err
	}
	defer relRows.Close()
	var links []access.Link
	for relRows.Next() {
		var l access.Link
		if err := relRows.Scan(&l.Source, &l.Target, &l.Kind); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	if err := relRows.Err(); err != nil {
		return nil, err
	}
	return access.Compute(records, links), nil
}

package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

// MetricsKeep is how long measurements are kept.
const MetricsKeep = 14 * 24 * time.Hour

// Point is one value at one time, in Unix seconds.
type Point struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
}

// AddMetrics records the values measured for one subject at one time.
func (s *Store) AddMetrics(ctx context.Context, subject string, at time.Time, values map[string]float64) error {
	if len(values) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for metric, v := range values {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO metrics (subject, metric, ts, value) VALUES (?, ?, ?, ?)`,
			subject, metric, at.Unix(), v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Metrics returns what was measured for a subject between two times, as the
// average of each step seconds, so a long range stays a few hundred points.
func (s *Store) Metrics(ctx context.Context, subject string, from, to time.Time, step int64) (map[string][]Point, error) {
	if step < 1 {
		step = 1
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT metric, (ts / ?) * ?, AVG(value) FROM metrics
		 WHERE subject = ? AND ts >= ? AND ts <= ?
		 GROUP BY metric, ts / ? ORDER BY metric, 2`,
		step, step, subject, from.Unix(), to.Unix(), step)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Point{}
	for rows.Next() {
		var metric string
		var p Point
		if err := rows.Scan(&metric, &p.T, &p.V); err != nil {
			return nil, err
		}
		out[metric] = append(out[metric], p)
	}
	return out, rows.Err()
}

// LatestMetrics returns the newest value of each measure of a subject,
// ignoring anything older than max.
func (s *Store) LatestMetrics(ctx context.Context, subject string, max time.Duration) (map[string]Point, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.metric, m.ts, m.value FROM metrics m
		 JOIN (SELECT metric, MAX(ts) AS ts FROM metrics WHERE subject = ? AND ts >= ? GROUP BY metric) l
		   ON l.metric = m.metric AND l.ts = m.ts
		 WHERE m.subject = ?`,
		subject, time.Now().Add(-max).Unix(), subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Point{}
	for rows.Next() {
		var metric string
		var p Point
		if err := rows.Scan(&metric, &p.T, &p.V); err != nil {
			return nil, err
		}
		out[metric] = p
	}
	return out, rows.Err()
}

// PruneMetrics deletes what was measured before the time given.
func (s *Store) PruneMetrics(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM metrics WHERE ts < ?`, before.Unix())
	return err
}

// DeleteMetrics forgets a subject, and everything under it when the subject
// ends in a slash, like "attachment:5/".
func (s *Store) DeleteMetrics(ctx context.Context, subject string) error {
	if strings.HasSuffix(subject, "/") || strings.HasSuffix(subject, ":") {
		_, err := s.db.ExecContext(ctx, `DELETE FROM metrics WHERE subject LIKE ? ESCAPE '\'`, escapeLike(subject)+"%")
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM metrics WHERE subject = ?`, subject)
	return err
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// MetricNames lists the measures recorded for a subject.
func (s *Store) MetricNames(ctx context.Context, subject string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT metric FROM metrics WHERE subject = ?`, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	sort.Strings(out)
	return out, rows.Err()
}

package store

import (
	"context"
	"database/sql"
)

// MetricsHome is the cluster whose VictoriaMetrics keeps the measurements, if
// one has been chosen.
func (s *Store) MetricsHome(ctx context.Context) (int64, bool, error) {
	var id sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT cluster_id FROM metrics_home WHERE id = 1`).Scan(&id); err != nil {
		return 0, false, err
	}
	return id.Int64, id.Valid, nil
}

// SetMetricsHome chooses the cluster, or none when clusterID is nil.
func (s *Store) SetMetricsHome(ctx context.Context, clusterID *int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE metrics_home SET cluster_id = ? WHERE id = 1`, clusterID)
	return err
}

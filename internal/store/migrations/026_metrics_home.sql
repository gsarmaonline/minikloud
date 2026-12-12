-- Measurements live in a VictoriaMetrics on a cluster, not in this database.
DROP TABLE metrics;

-- The cluster whose VictoriaMetrics holds them. There is one row, and no
-- cluster until one is chosen.
CREATE TABLE metrics_home (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    cluster_id INTEGER REFERENCES clusters (id) ON DELETE SET NULL
);
INSERT INTO metrics_home (id) VALUES (1);

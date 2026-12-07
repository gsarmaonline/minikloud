-- Apps: a spec deployed to a cluster (see internal/spec and internal/deploy).
CREATE TABLE apps (
    id          INTEGER PRIMARY KEY,
    name        TEXT    NOT NULL UNIQUE,
    cluster_id  INTEGER NOT NULL REFERENCES clusters(id),
    spec        BLOB    NOT NULL,                 -- sealed canonical spec YAML (holds secrets)
    status      TEXT    NOT NULL DEFAULT 'draft', -- draft, deploying, deployed, failed
    deployed_at INTEGER,
    created_at  INTEGER NOT NULL
);

-- App jobs also carry the cluster, so one job runs per cluster at a time.
ALTER TABLE jobs ADD COLUMN app_id INTEGER REFERENCES apps(id) ON DELETE SET NULL;

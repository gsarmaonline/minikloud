-- k3s clusters. Each node belongs to at most one cluster (nodes.cluster_id).
CREATE TABLE clusters (
    id             INTEGER PRIMARY KEY,
    name           TEXT    NOT NULL UNIQUE,
    token          TEXT    NOT NULL,                  -- k3s join token (secret)
    kubeconfig     TEXT    NOT NULL DEFAULT '',       -- admin kubeconfig (secret)
    server_node_id INTEGER REFERENCES nodes(id),      -- NULL until a server is chosen
    created_at     INTEGER NOT NULL
);

ALTER TABLE nodes ADD COLUMN cluster_id  INTEGER REFERENCES clusters(id);
ALTER TABLE nodes ADD COLUMN k3s_role    TEXT NOT NULL DEFAULT '';     -- '', 'server', 'agent'
ALTER TABLE nodes ADD COLUMN k3s_status  TEXT NOT NULL DEFAULT 'none'; -- none, installing, installed, failed, uninstalling
ALTER TABLE nodes ADD COLUMN k3s_version TEXT NOT NULL DEFAULT '';

-- Long-running operations on nodes, with their output.
CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY,
    node_id     INTEGER REFERENCES nodes(id) ON DELETE SET NULL,
    kind        TEXT    NOT NULL,                     -- k3s-install, k3s-uninstall
    status      TEXT    NOT NULL,                     -- running, succeeded, failed
    log         TEXT    NOT NULL DEFAULT '',
    error       TEXT    NOT NULL DEFAULT '',
    started_at  INTEGER NOT NULL,
    finished_at INTEGER
);
CREATE INDEX jobs_node_id ON jobs(node_id, id);

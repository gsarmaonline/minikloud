-- Platform components on clusters (see internal/platform).

-- The bundle version a cluster last applied completely; '' before the first.
ALTER TABLE clusters ADD COLUMN platform_bundle TEXT NOT NULL DEFAULT '';

-- Optional components the user turned on for a cluster. Required components
-- are not listed: every cluster has them.
CREATE TABLE cluster_addons (
    cluster_id INTEGER NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    component  TEXT    NOT NULL,
    PRIMARY KEY (cluster_id, component)
);

-- What is installed on a cluster: the component version and a hash of the
-- rendered manifest, so a changed setting is seen as a change.
CREATE TABLE cluster_components (
    cluster_id  INTEGER NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    component   TEXT    NOT NULL,
    version     TEXT    NOT NULL,
    config_hash TEXT    NOT NULL,
    applied_at  INTEGER NOT NULL,
    PRIMARY KEY (cluster_id, component)
);

-- Cluster-wide jobs (platform apply) have a cluster and no node.
ALTER TABLE jobs ADD COLUMN cluster_id INTEGER REFERENCES clusters(id) ON DELETE SET NULL;
CREATE INDEX jobs_cluster_id ON jobs(cluster_id, id);

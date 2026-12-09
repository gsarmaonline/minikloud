-- Environments: named places an app runs in (dev, staging, prod, anything).
-- A deployment is an app row that belongs to one; its name is "<base>-<env>"
-- and every deployment of an app shares the base name.
CREATE TABLE environments (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    cluster_id INTEGER REFERENCES clusters(id) ON DELETE SET NULL, -- where its apps go by default
    created_at INTEGER NOT NULL
);

ALTER TABLE apps ADD COLUMN environment_id INTEGER REFERENCES environments(id);
ALTER TABLE apps ADD COLUMN base TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX apps_base_environment ON apps(base, environment_id) WHERE environment_id IS NOT NULL;

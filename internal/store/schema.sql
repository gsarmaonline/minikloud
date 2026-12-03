CREATE TABLE IF NOT EXISTS scans (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    trigger        TEXT    NOT NULL,           -- scheduled | manual
    status         TEXT    NOT NULL,           -- running | succeeded | partial | failed
    account_id     TEXT    NOT NULL DEFAULT '',
    started_at     INTEGER NOT NULL,           -- unix millis
    finished_at    INTEGER,
    resource_count INTEGER NOT NULL DEFAULT 0,
    errors         TEXT    NOT NULL DEFAULT '[]', -- JSON []CollectorError
    error          TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS resources (
    arn              TEXT PRIMARY KEY,
    account_id       TEXT    NOT NULL,
    region           TEXT    NOT NULL,
    service          TEXT    NOT NULL,
    type             TEXT    NOT NULL,
    resource_id      TEXT    NOT NULL,
    name             TEXT    NOT NULL,
    state            TEXT    NOT NULL,
    tags             TEXT    NOT NULL DEFAULT '{}',
    data             TEXT    NOT NULL DEFAULT '{}',
    collector        TEXT    NOT NULL,
    collector_region TEXT    NOT NULL,
    first_seen       INTEGER NOT NULL,
    last_seen        INTEGER NOT NULL,
    deleted_at       INTEGER,
    last_scan_id     INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS resources_collector_idx
    ON resources (account_id, collector, collector_region);
CREATE INDEX IF NOT EXISTS resources_type_idx ON resources (type);
CREATE INDEX IF NOT EXISTS resources_region_idx ON resources (region);

CREATE TABLE IF NOT EXISTS relationships (
    source_arn TEXT NOT NULL,
    target_arn TEXT NOT NULL,
    kind       TEXT NOT NULL,
    PRIMARY KEY (source_arn, target_arn, kind)
);

CREATE INDEX IF NOT EXISTS relationships_target_idx ON relationships (target_arn);

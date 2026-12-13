-- The result of the last restore test of each backed-up database: a backup
-- is restored into a scratch database and read, to know that it works.
CREATE TABLE backup_checks (
    app_id      INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    attachment  TEXT NOT NULL,
    file        TEXT NOT NULL,
    source      TEXT NOT NULL,   -- local (the volume) or offsite (the bucket)
    status      TEXT NOT NULL,   -- ok, failed or skipped
    detail      TEXT NOT NULL,
    checked_at  INTEGER NOT NULL,
    PRIMARY KEY (app_id, attachment)
);

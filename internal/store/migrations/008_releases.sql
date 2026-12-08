-- Every deploy of an app records the spec it ran, with the images of built
-- services pinned, so a release can be run again without building anything.
CREATE TABLE releases (
    id         INTEGER PRIMARY KEY,
    app_id     INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    version    INTEGER NOT NULL,
    job_id     INTEGER REFERENCES jobs(id) ON DELETE SET NULL,
    spec       BLOB    NOT NULL,                 -- sealed spec YAML (holds secrets)
    trigger    TEXT    NOT NULL DEFAULT 'manual', -- manual, webhook, rollback
    created_at INTEGER NOT NULL,
    UNIQUE (app_id, version)
);

-- The secret in the URL a Git host calls to deploy the app on a push.
ALTER TABLE apps ADD COLUMN hook_token TEXT NOT NULL DEFAULT '';

-- What an app has asked a cloud account to make for it, and what is known
-- about it. A row outlives its app when the resource is kept, so the
-- resource can still be found and destroyed.
CREATE TABLE app_resources (
    app_name    TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    kind        TEXT    NOT NULL,
    module      TEXT    NOT NULL,
    account     TEXT    NOT NULL,
    -- vars is the JSON of the module's inputs as last applied.
    vars        TEXT    NOT NULL DEFAULT '{}',
    -- state is the Terraform state that holds it.
    state       TEXT    NOT NULL,
    -- status is applied, drifted, failed, or detached (kept after its app
    -- or its entry in the spec went away).
    status      TEXT    NOT NULL,
    message     TEXT    NOT NULL DEFAULT '',
    observed_at INTEGER NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (app_name, name)
);

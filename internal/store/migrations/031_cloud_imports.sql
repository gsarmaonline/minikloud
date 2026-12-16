-- Things that already exist in a cloud account and were imported to be shown in
-- minikloud. minikloud did not make them and never changes or deletes them:
-- forgetting a row is all that removing an import does.
CREATE TABLE cloud_imports (
    id          INTEGER PRIMARY KEY,
    account_id  INTEGER NOT NULL REFERENCES cloud_accounts(id) ON DELETE CASCADE,
    kind        TEXT    NOT NULL,            -- bucket
    external_id TEXT    NOT NULL,            -- the provider's id of the thing
    name        TEXT    NOT NULL,
    region      TEXT    NOT NULL DEFAULT '',
    tags        TEXT    NOT NULL DEFAULT '{}',
    details     TEXT    NOT NULL DEFAULT '{}',
    status      TEXT    NOT NULL,            -- ok, missing, error
    message     TEXT    NOT NULL DEFAULT '',
    imported_at INTEGER NOT NULL,
    synced_at   INTEGER NOT NULL,
    UNIQUE (account_id, kind, external_id)
);

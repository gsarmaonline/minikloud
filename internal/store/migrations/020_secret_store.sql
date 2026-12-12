-- Where minikloud keeps the secrets that apps refer to as secret://name.
-- One row: the admin's choice of backend. The token is sealed.
CREATE TABLE secret_store (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    kind         TEXT    NOT NULL,
    address      TEXT    NOT NULL DEFAULT '',
    mount        TEXT    NOT NULL DEFAULT '',
    token_sealed BLOB,
    updated_at   INTEGER NOT NULL
);

-- The built-in backend: every secret is a set of fields, sealed as JSON.
CREATE TABLE managed_secrets (
    path       TEXT PRIMARY KEY,
    sealed     BLOB    NOT NULL,
    updated_at INTEGER NOT NULL
);

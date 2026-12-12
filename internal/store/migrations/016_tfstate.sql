-- Terraform state kept by minikloud, served to Terraform as its "http" backend.
-- The state is sealed: it holds secrets. Only a hash of the token that
-- guards it is kept.
CREATE TABLE tf_states (
    name       TEXT    PRIMARY KEY,
    token_hash BLOB    NOT NULL,
    -- version counts the writes; 0 means there is no state yet.
    version    INTEGER NOT NULL DEFAULT 0,
    state      BLOB,
    -- serial and lineage are the state's own, read from it when it is written.
    serial     INTEGER NOT NULL DEFAULT 0,
    lineage    TEXT    NOT NULL DEFAULT '',
    -- lock_id is empty when nobody holds the lock; lock_info is what Terraform
    -- sent when it took it, which it shows to the next one who is refused.
    lock_id    TEXT    NOT NULL DEFAULT '',
    lock_info  TEXT    NOT NULL DEFAULT '',
    locked_at  INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

-- Every write is kept, so a bad apply can be undone.
CREATE TABLE tf_state_versions (
    name       TEXT    NOT NULL REFERENCES tf_states(name) ON DELETE CASCADE,
    version    INTEGER NOT NULL,
    state      BLOB    NOT NULL,
    serial     INTEGER NOT NULL,
    lineage    TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (name, version)
);

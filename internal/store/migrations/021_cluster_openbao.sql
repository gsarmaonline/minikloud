-- An OpenBao that minikloud installed on a cluster, and what it needs to
-- keep it usable: the key that unseals it and its root token, both sealed.
CREATE TABLE cluster_openbao (
    cluster_id        INTEGER PRIMARY KEY REFERENCES clusters(id) ON DELETE CASCADE,
    unseal_key_sealed BLOB    NOT NULL,
    root_token_sealed BLOB    NOT NULL,
    -- ready is 1 once the secrets engine is enabled.
    ready             INTEGER NOT NULL DEFAULT 0,
    created_at        INTEGER NOT NULL
);

-- The secret store can be the OpenBao of a cluster.
ALTER TABLE secret_store ADD COLUMN cluster_id INTEGER;

-- What a cluster's cloud servers should be. minikloud makes it so, and checks
-- now and then that it still is.
CREATE TABLE cloud_desired (
    cluster_id   INTEGER PRIMARY KEY REFERENCES clusters(id) ON DELETE CASCADE,
    account_id   INTEGER NOT NULL REFERENCES cloud_accounts(id),
    -- size and location are for servers still to be created.
    size         TEXT    NOT NULL,
    location     TEXT    NOT NULL,
    count        INTEGER NOT NULL,
    -- generation grows with every change of what is wanted.
    generation   INTEGER NOT NULL,
    -- status is pending (to be made so), in_sync, drifted (it was made so and
    -- has changed since) or failed (retries gave up).
    status       TEXT    NOT NULL,
    message      TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_attempt INTEGER NOT NULL DEFAULT 0,
    observed_at  INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL
);

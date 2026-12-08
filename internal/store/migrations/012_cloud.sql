-- Cloud accounts: the API token minikloud creates servers with. The token is
-- sealed.
CREATE TABLE cloud_accounts (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    provider   TEXT    NOT NULL,
    token      BLOB    NOT NULL,
    created_at INTEGER NOT NULL
);

-- A node that is a server minikloud created at a provider, and so can delete.
CREATE TABLE cloud_servers (
    node_id     INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    account_id  INTEGER NOT NULL REFERENCES cloud_accounts(id),
    provider_id TEXT    NOT NULL
);

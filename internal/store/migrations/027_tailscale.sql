-- A cluster whose servers join the tailnet: minikloud reaches them, and they
-- reach each other, over Tailscale, and the firewall closes SSH.
ALTER TABLE clusters ADD COLUMN tailscale INTEGER NOT NULL DEFAULT 0;

-- The public address of a server that is reached on the tailnet, which is
-- where app domains point. Empty for a server reached at its public address.
ALTER TABLE nodes ADD COLUMN public_host TEXT NOT NULL DEFAULT '';

-- The auth key new servers join the tailnet with (sealed). One row; no key
-- until one is saved.
CREATE TABLE tailscale (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    auth_key BLOB
);
INSERT INTO tailscale (id) VALUES (1);

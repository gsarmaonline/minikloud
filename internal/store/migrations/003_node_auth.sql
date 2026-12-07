-- How minikloud authenticates to a node over SSH.
--   minikloud_key: minikloud's own key (no secret stored)
--   password:      a stored password
--   private_key:   a stored private key (and optional passphrase)
ALTER TABLE nodes ADD COLUMN auth_method TEXT NOT NULL DEFAULT 'minikloud_key';
-- AES-GCM sealed JSON credentials; NULL for minikloud_key.
ALTER TABLE nodes ADD COLUMN auth_secret BLOB;

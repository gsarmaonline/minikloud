-- A read-only cloud account is only ever read from: minikloud makes, changes
-- and deletes nothing at the provider with it, whatever its token allows.
ALTER TABLE cloud_accounts ADD COLUMN read_only INTEGER NOT NULL DEFAULT 0;

-- Certificates: the contact email Let's Encrypt needs. Empty means the
-- cluster serves apps over plain HTTP. Staging issues untrusted
-- certificates without the production rate limits, for trying a setup.
ALTER TABLE clusters ADD COLUMN acme_email   TEXT    NOT NULL DEFAULT '';
ALTER TABLE clusters ADD COLUMN acme_staging INTEGER NOT NULL DEFAULT 0;

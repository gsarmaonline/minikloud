-- A push webhook can be signed: the Git host signs what it sends with a secret
-- both sides know (GitHub's secret field, GitLab's secret token). The secret is
-- sealed. hook_signed makes minikloud refuse a push that is not signed.
ALTER TABLE apps ADD COLUMN hook_secret_sealed BLOB;
ALTER TABLE apps ADD COLUMN hook_signed INTEGER NOT NULL DEFAULT 0;

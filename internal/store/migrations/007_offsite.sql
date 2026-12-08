-- Offsite backups: where backups are copied to, sealed with the rest of
-- the secrets (it holds an access key). Empty means backups stay on the
-- cluster.
ALTER TABLE clusters ADD COLUMN offsite BLOB NOT NULL DEFAULT x'';

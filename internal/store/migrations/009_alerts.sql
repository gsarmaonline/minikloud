-- Alerts: a webhook that is told when a deploy or backup fails or a pod keeps
-- crashing. The URL usually holds a token, so it is sealed. Empty means off.
ALTER TABLE clusters ADD COLUMN alert_url BLOB NOT NULL DEFAULT x'';

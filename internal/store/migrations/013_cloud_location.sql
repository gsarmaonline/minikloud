-- Where a cloud server was created (a Hetzner location, an AWS region): needed
-- to find the firewall of its cluster again when the server is destroyed.
ALTER TABLE cloud_servers ADD COLUMN location TEXT NOT NULL DEFAULT '';

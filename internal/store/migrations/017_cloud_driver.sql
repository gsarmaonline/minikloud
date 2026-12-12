-- How a server was made, so it is changed the same way: "native" through the
-- provider's API, "terraform" through Terraform with the state minikloud keeps.
-- The size is what it was created with, which Terraform needs to describe it.
ALTER TABLE cloud_servers ADD COLUMN driver TEXT NOT NULL DEFAULT 'native';
ALTER TABLE cloud_servers ADD COLUMN size   TEXT NOT NULL DEFAULT '';

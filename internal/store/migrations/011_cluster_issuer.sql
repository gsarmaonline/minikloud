-- The cert-manager ClusterIssuer that certificates for a cluster's app domains
-- are requested from, on a cluster minikloud did not install cert-manager on.
ALTER TABLE clusters ADD COLUMN issuer TEXT NOT NULL DEFAULT '';

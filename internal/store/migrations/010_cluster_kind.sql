-- How minikloud reaches a cluster: "k3s" installs k3s on SSH nodes and runs
-- everything on its server node; "kubeconfig" uses a cluster that exists.
ALTER TABLE clusters ADD COLUMN kind TEXT NOT NULL DEFAULT 'k3s';

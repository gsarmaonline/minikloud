-- The nodes of an imported cluster, as they were when it was last looked at.
ALTER TABLE cloud_imports ADD COLUMN nodes TEXT NOT NULL DEFAULT '[]';

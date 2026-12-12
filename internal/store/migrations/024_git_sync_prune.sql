-- Sync may delete an app whose file was removed from the repository.
ALTER TABLE git_sync ADD COLUMN prune INTEGER NOT NULL DEFAULT 0;

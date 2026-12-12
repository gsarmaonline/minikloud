-- Git sync: a repository that mirrors minikloud's configuration, or that
-- minikloud applies. One row; the token and the hook secret are sealed.
CREATE TABLE git_sync (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    repo        TEXT    NOT NULL DEFAULT '',
    branch      TEXT    NOT NULL DEFAULT 'main',
    token       BLOB    NOT NULL DEFAULT x'',
    -- off, export (minikloud writes the repository) or sync (the repository
    -- is applied to minikloud).
    mode        TEXT    NOT NULL DEFAULT 'off',
    hook_secret BLOB    NOT NULL DEFAULT x'',
    -- The commit last exported or applied.
    last_commit TEXT    NOT NULL DEFAULT '',
    last_run    INTEGER NOT NULL DEFAULT 0,
    last_error  TEXT    NOT NULL DEFAULT '',
    -- JSON: what the last run did with each file.
    report      BLOB    NOT NULL DEFAULT x''
);
INSERT INTO git_sync (id) VALUES (1);

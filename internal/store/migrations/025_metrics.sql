-- One value of one measure of one thing at one time. The subject is "node:2",
-- "app:5" or "attachment:5/db"; the measure is "cpu", "mem" and so on.
CREATE TABLE metrics (
    subject TEXT NOT NULL,
    metric  TEXT NOT NULL,
    ts      INTEGER NOT NULL,
    value   REAL NOT NULL,
    PRIMARY KEY (subject, metric, ts)
) WITHOUT ROWID;

CREATE INDEX metrics_ts ON metrics (ts);

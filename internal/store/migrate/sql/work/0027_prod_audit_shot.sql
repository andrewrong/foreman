-- D-503: foreman prod shot is audited like the other tools. SQLite cannot
-- change a CHECK in place, so prod_audit is rebuilt with 'shot' allowed.
CREATE TABLE prod_audit_new (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    ts          TEXT NOT NULL,
    caller      TEXT NOT NULL,
    project     TEXT NOT NULL,
    tool        TEXT NOT NULL CHECK (tool IN ('list', 'log', 'sql', 'http', 'shot', 'audit')),
    target      TEXT NOT NULL DEFAULT '',
    args_digest TEXT NOT NULL DEFAULT '',
    access      TEXT NOT NULL DEFAULT '-' CHECK (access IN ('ro', 'rw', '-')),
    rows        INTEGER NOT NULL DEFAULT 0,
    truncated   INTEGER NOT NULL DEFAULT 0,
    redactions  INTEGER NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    result      TEXT NOT NULL CHECK (result IN ('ok', 'denied', 'error', 'timeout')),
    reason      TEXT NOT NULL DEFAULT ''
);
INSERT INTO prod_audit_new (id, ts, caller, project, tool, target, args_digest, access, rows, truncated, redactions, duration_ms, result, reason)
    SELECT id, ts, caller, project, tool, target, args_digest, access, rows, truncated, redactions, duration_ms, result, reason FROM prod_audit;
DROP TABLE prod_audit;
ALTER TABLE prod_audit_new RENAME TO prod_audit;
CREATE INDEX prod_audit_project_ts ON prod_audit (project, ts);

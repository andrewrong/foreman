-- D-335 PR-15: one row per foreman prod call (denied and failed calls too).
-- Content returned to the caller is never stored; args_digest holds the redacted,
-- truncated SQL text plus its sha256, or the log/http arguments.
CREATE TABLE prod_audit (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    ts          TEXT NOT NULL,
    caller      TEXT NOT NULL,
    project     TEXT NOT NULL,
    tool        TEXT NOT NULL CHECK (tool IN ('list', 'log', 'sql', 'http', 'audit')),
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
CREATE INDEX prod_audit_project_ts ON prod_audit (project, ts);

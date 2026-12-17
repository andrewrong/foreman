-- D-506: one row per operation the web console asked of foremand, allowed or
-- refused. op names the operation (sync_now), source who asked (web). The
-- rate limit of sync_now reads the last allowed row, so it survives a restart.
CREATE TABLE web_audit (
    id     INTEGER PRIMARY KEY AUTOINCREMENT,
    ts     TEXT NOT NULL,
    op     TEXT NOT NULL,
    source TEXT NOT NULL,
    result TEXT NOT NULL CHECK (result IN ('allowed', 'refused')),
    reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX web_audit_op_result_ts ON web_audit (op, result, ts);

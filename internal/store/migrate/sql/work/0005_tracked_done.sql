-- D-125: requirements of tracking-only projects are done when the tracked
-- branch carries a commit with their Req trailer; foremand records that here
-- (hourly scan). The state machine is not involved.
CREATE TABLE tracked_done (
    req_id       TEXT PRIMARY KEY REFERENCES requirements (id),
    sha          TEXT NOT NULL,
    committed_at TEXT NOT NULL
) WITHOUT ROWID;

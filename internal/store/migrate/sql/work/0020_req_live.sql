-- D-331: a merged requirement is complete when its commit runs in the managed
-- service ("live"), not at merge. One row per merged requirement: the squash
-- commit, the files the merge changed, and when it went live (by a keeper deploy,
-- or at merge when the diff only touches test/doc paths or the project has no service).
CREATE TABLE req_live (
    req_id       TEXT PRIMARY KEY REFERENCES requirements (id),
    project      TEXT NOT NULL,
    merged_at    TEXT NOT NULL,
    merge_sha    TEXT NOT NULL DEFAULT '',
    files        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(files)),
    state        TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'live')),
    how          TEXT NOT NULL DEFAULT '' CHECK (how IN ('', 'deploy', 'no_deploy', 'no_service')),
    live_at      TEXT,
    live_commit  TEXT,
    alarmed_at   TEXT,   -- the not-live alarm went out (once per requirement)
    recovered_at TEXT    -- the "now live" notice after an alarm went out
) WITHOUT ROWID;

-- D-331 6: a stuck or handed-back requirement is sent to Telegram once per stuck
-- period (since = the time of its last event), after it stayed unhandled for 24h.
CREATE TABLE stuck_notices (
    req_id  TEXT NOT NULL,
    since   TEXT NOT NULL,
    sent_at TEXT NOT NULL,
    PRIMARY KEY (req_id, since)
) WITHOUT ROWID;

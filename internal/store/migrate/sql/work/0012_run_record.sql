-- D-194: the run record of a finished requirement, the owner's actions on it, the first-round CI result
-- of its pull request, and the anomaly notes of the daily digest.
ALTER TABLE pull_requests ADD COLUMN first_ci TEXT CHECK (first_ci IN ('pass', 'fail'));

CREATE TABLE owner_actions (
    id     INTEGER PRIMARY KEY AUTOINCREMENT,
    req_id TEXT NOT NULL,
    kind   TEXT NOT NULL CHECK (kind IN ('resume', 'cancel', 'answer')),
    detail TEXT NOT NULL DEFAULT '',
    at     TEXT NOT NULL
);
CREATE INDEX owner_actions_req ON owner_actions (req_id);

CREATE TABLE run_records (
    req_id        TEXT PRIMARY KEY,
    outcome       TEXT NOT NULL CHECK (outcome IN ('merged', 'dropped', 'cancelled')),
    finished_at   TEXT NOT NULL,
    total_seconds INTEGER NOT NULL,
    retries       INTEGER NOT NULL,
    first_ci      TEXT NOT NULL CHECK (first_ci IN ('pass', 'fail', 'none')),
    interventions INTEGER NOT NULL,
    cost_usd      REAL NOT NULL,
    steps         TEXT NOT NULL CHECK (json_valid(steps)),
    noted         INTEGER NOT NULL DEFAULT 0 CHECK (noted IN (0, 1))
) WITHOUT ROWID;
CREATE INDEX run_records_finished ON run_records (finished_at);

CREATE TABLE run_notes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    day        TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('ci_first_fail', 'manual', 'retries')),
    reqs       TEXT NOT NULL CHECK (json_valid(reqs)),
    note       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    reported   INTEGER NOT NULL DEFAULT 0 CHECK (reported IN (0, 1)),
    UNIQUE (day, kind)
);

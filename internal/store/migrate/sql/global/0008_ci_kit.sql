-- D-192 (CI coverage kit): OB-19 and the state of the reminders.

-- Projects that were onboarded before OB-19 existed keep being served while
-- CI gaps exist (a warning); a project not in this table is new and is not
-- accepted while it has gaps. Projects whose latest check had no failure are
-- grandfathered here.
CREATE TABLE onboarding_ci (
    project TEXT PRIMARY KEY,
    since   TEXT NOT NULL      -- RFC 3339, UTC
);
INSERT INTO onboarding_ci(project, since)
    SELECT project, MIN(checked_at) FROM onboarding_checks
    GROUP BY project HAVING SUM(status = 'fail') = 0;

-- Per project: when the CI workflow files were last read, what jobs they had,
-- when the daily gap reminder was last sent and which parse error was told.
CREATE TABLE ci_kit (
    project     TEXT PRIMARY KEY,
    checked_at  TEXT NOT NULL,
    inventory   TEXT NOT NULL,             -- sorted "file#job" keys, one per line
    reminded_at TEXT NOT NULL DEFAULT '',
    parse_err   TEXT NOT NULL DEFAULT ''
);

-- The requirements whose first CI result was already looked at.
CREATE TABLE ci_first (
    project TEXT NOT NULL,
    req     TEXT NOT NULL,
    at      TEXT NOT NULL,
    PRIMARY KEY (project, req)
);

-- A job that has a local L0 and still failed a requirement's first CI run.
CREATE TABLE ci_drift (
    project TEXT NOT NULL,
    job     TEXT NOT NULL,                 -- "file#job"
    req     TEXT NOT NULL,
    at      TEXT NOT NULL,
    PRIMARY KEY (project, job, req)
);

-- Notices that are sent at most once per period.
CREATE TABLE ci_notice (
    project TEXT NOT NULL,
    key     TEXT NOT NULL,
    at      TEXT NOT NULL,
    PRIMARY KEY (project, key)
);

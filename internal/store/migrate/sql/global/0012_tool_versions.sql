-- D-535 (central tool version table): one version per tool for all managed
-- projects, which projects follow it, and the requirements foreman filed to
-- make a project's mise.toml follow it.
CREATE TABLE tool_versions (
    tool         TEXT PRIMARY KEY,
    version      TEXT NOT NULL,
    prev_version TEXT NOT NULL DEFAULT '',
    seen_at      TEXT NOT NULL      -- RFC 3339, UTC: when the version was last confirmed
);

-- A project with no row is undecided (the owner is asked); one with follow = 0
-- opted out. Projects onboarded before the table existed follow.
CREATE TABLE tool_follow (
    project TEXT PRIMARY KEY,
    follow  INTEGER NOT NULL CHECK (follow IN (0, 1))
);
INSERT INTO tool_follow(project, follow)
    SELECT project, 1 FROM (
        SELECT project FROM onboarding_checks
        UNION SELECT project FROM onboarding_baseline
        UNION SELECT project FROM admission_since
        UNION SELECT project FROM onboarding_ci
    );

CREATE TABLE tool_requests (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    project  TEXT NOT NULL,
    req_id   TEXT NOT NULL,
    target   TEXT NOT NULL,         -- the target set: tool=version,... sorted
    filed_at TEXT NOT NULL,
    ended_at TEXT,                  -- when the requirement was first seen ended
    noted    INTEGER NOT NULL DEFAULT 0 CHECK (noted IN (0, 1))
);
CREATE INDEX tool_requests_project ON tool_requests(project, id);

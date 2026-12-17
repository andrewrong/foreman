-- D-494: the GitHub mirror. foremand's background job copies the pull requests
-- of every served project's repository here; the web console reads only these
-- tables, so opening a page never costs a GitHub call. Times are RFC3339 UTC.
-- The requirement a PR belongs to is not stored: it is joined from
-- requirements.branch when the rows are read.
CREATE TABLE gh_pulls (
    repo        TEXT NOT NULL,
    project     TEXT NOT NULL,
    number      INTEGER NOT NULL,
    title       TEXT NOT NULL,
    url         TEXT NOT NULL,
    author      TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL CHECK (state IN ('open', 'merged', 'closed')),
    draft       INTEGER NOT NULL DEFAULT 0 CHECK (draft IN (0, 1)),
    head_branch TEXT NOT NULL DEFAULT '',
    head_sha    TEXT NOT NULL DEFAULT '',
    base_branch TEXT NOT NULL DEFAULT '',
    ci          TEXT NOT NULL DEFAULT 'none' CHECK (ci IN ('success', 'failure', 'pending', 'error', 'none')),
    review      TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT '',
    updated_at  TEXT NOT NULL,
    merged_at   TEXT NOT NULL DEFAULT '',
    closed_at   TEXT NOT NULL DEFAULT '',
    synced_at   TEXT NOT NULL,
    PRIMARY KEY (repo, number)
) WITHOUT ROWID;
CREATE INDEX gh_pulls_project ON gh_pulls (project, updated_at);

-- One row per mirrored repository: when the last attempt and the last success
-- were, when the last full read was, why the last attempt failed, and until when
-- nothing is asked of GitHub (rate limit).
CREATE TABLE gh_sync (
    repo          TEXT PRIMARY KEY,
    project       TEXT NOT NULL,
    last_try_at   TEXT NOT NULL DEFAULT '',
    last_ok_at    TEXT NOT NULL DEFAULT '',
    last_full_at  TEXT NOT NULL DEFAULT '',
    last_error    TEXT NOT NULL DEFAULT '',
    backoff_until TEXT NOT NULL DEFAULT ''
) WITHOUT ROWID;

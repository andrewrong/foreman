-- onboarding.yaml / D-127, D-133: the result of each onboarding check per
-- project (one row per OB id, replaced by every run), and the privacy
-- baseline of OB-8. Neither holds matched text: details name files, rules and
-- counts only.
CREATE TABLE onboarding_checks (
    project    TEXT NOT NULL,
    ob_id      TEXT NOT NULL,   -- OB-4 .. OB-8 (others are reported as unchecked, not stored)
    status     TEXT NOT NULL,   -- pass | fail | unconfirmed
    detail     TEXT NOT NULL,
    actor      TEXT NOT NULL,   -- who must act when status is not pass
    checked_at TEXT NOT NULL,   -- RFC 3339, UTC
    PRIMARY KEY (project, ob_id)
);
CREATE TABLE onboarding_baseline (
    project    TEXT PRIMARY KEY,
    ref        TEXT NOT NULL,   -- commit scanned
    files      INTEGER NOT NULL,
    skipped    INTEGER NOT NULL,
    summary    TEXT NOT NULL,   -- JSON: hits grouped by rule and kind, top files per kind
    checked_at TEXT NOT NULL
);

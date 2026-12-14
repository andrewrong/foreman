-- D-425 (onboarding rehearsal): the latest rehearsal of a project. Admission
-- item S7 reads it; `foreman onboard rehearse` writes it.
CREATE TABLE onboarding_rehearsal (
    project TEXT PRIMARY KEY,
    passed  INTEGER NOT NULL,   -- 1 = every step passed
    at      TEXT NOT NULL,      -- RFC3339 UTC, from internal/clock
    detail  TEXT NOT NULL,      -- the report text
    base_sha    TEXT NOT NULL DEFAULT '',  -- base head the rehearsal ran on
    config_hash TEXT NOT NULL DEFAULT ''   -- hash of the project's configuration then
);

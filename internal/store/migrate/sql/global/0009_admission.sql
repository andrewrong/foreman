-- D-323 (project admission standard): the date of the first admission check
-- of a project that was onboarded before the standard existed; its default
-- rectification deadline is this date plus 30 days.
CREATE TABLE admission_since (
    project TEXT PRIMARY KEY,
    since   TEXT NOT NULL      -- YYYY-MM-DD, UTC, from internal/clock
);

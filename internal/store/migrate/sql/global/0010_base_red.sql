-- D-371: the red streak of a project's default branch. A row exists while the
-- branch is red; since is when the streak was first seen and notified is set
-- once the owner has been told, so a restart neither loses the age nor repeats.
CREATE TABLE base_red (
    project  TEXT PRIMARY KEY,
    since    TEXT NOT NULL,
    notified INTEGER NOT NULL DEFAULT 0 CHECK (notified IN (0, 1))
);

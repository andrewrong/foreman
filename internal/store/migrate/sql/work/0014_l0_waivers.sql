-- D-224: a coder result that waived the L0 script (l0_waiver) is recorded on its run, so status can show how often.
CREATE TABLE l0_waivers (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id  TEXT NOT NULL,
    step_id TEXT NOT NULL,
    reason  TEXT NOT NULL,
    at      TEXT NOT NULL
);
CREATE INDEX l0_waivers_at ON l0_waivers (at);

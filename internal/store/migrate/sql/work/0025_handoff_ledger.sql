-- D-454: one row per hand-off of a requirement: the class of its cause, who it
-- was routed to, when, and who finally settled it and why. A hand-off that stays
-- unanswered past notify.handoff_escalate_after is told to the owner once
-- (escalated_at); the summary is the failure text the owner line is built from.
CREATE TABLE handoffs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    req_id       TEXT NOT NULL,
    class        TEXT NOT NULL CHECK (class IN ('foreman', 'requirement', 'owner')),
    step         TEXT NOT NULL,
    summary      TEXT NOT NULL,
    raised_at    TEXT NOT NULL,
    answered_at  TEXT,
    answerer     TEXT,
    reason       TEXT,
    escalated_at TEXT
);
CREATE INDEX handoffs_open ON handoffs (answered_at, escalated_at, class);
CREATE INDEX handoffs_req ON handoffs (req_id, id);

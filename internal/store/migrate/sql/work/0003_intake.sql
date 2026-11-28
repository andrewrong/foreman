-- Intake over Telegram (D-098, spec/design/protocol-intake.yaml tables).
-- A draft is a requirements row with status = 'draft'; its conversation is
-- intake_turns, and what the requirements columns cannot hold is intake_drafts.

-- One row per owner message and per intake reply. An owner turn is answered
-- once an intake turn with a higher seq exists, so the queue of messages that
-- arrived during a Run needs no table of its own (D-098 ④).
CREATE TABLE intake_turns (
    req_id  TEXT NOT NULL REFERENCES requirements (id),
    seq     INTEGER NOT NULL,
    speaker TEXT NOT NULL CHECK (speaker IN ('owner', 'intake')),
    text    TEXT NOT NULL,
    at      TEXT NOT NULL,
    PRIMARY KEY (req_id, seq)
) WITHOUT ROWID;

CREATE TABLE intake_drafts (
    req_id      TEXT PRIMARY KEY REFERENCES requirements (id),
    -- the last draft.json foremand accepted (readable, size s|m|l); '' before the first turn
    doc         TEXT NOT NULL DEFAULT '',
    -- why the last turn's draft.json was refused or is not ready, shown to the next turn
    problems    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(problems)),
    -- owner turns up to this seq have been answered by a finished Run
    answered    INTEGER NOT NULL DEFAULT 0,
    -- the newest owner turn the Run in flight reads (becomes answered when it ends)
    reading     INTEGER NOT NULL DEFAULT 0,
    -- the Run whose results are stored (a repeated collect does not store them twice)
    applied_run TEXT NOT NULL DEFAULT '',
    -- the Run whose reply carries the live [提交] button; '' when none (a new owner message clears it)
    offered_run TEXT NOT NULL DEFAULT '',
    cancelled   INTEGER NOT NULL DEFAULT 0 CHECK (cancelled IN (0, 1)),
    touched_at  TEXT NOT NULL
) WITHOUT ROWID;

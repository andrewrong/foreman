-- D-378: notes that windows leave for the development window (main) while it is
-- closed. A note stays open until main marks it done.
CREATE TABLE main_notes (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    ts          TEXT NOT NULL,
    from_window TEXT NOT NULL,
    text        TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done')),
    done_at     TEXT
);
CREATE INDEX main_notes_status ON main_notes (status, id);

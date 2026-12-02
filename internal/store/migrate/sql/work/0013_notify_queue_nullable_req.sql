-- D-209: a notice that belongs to no requirement (a rejected inbox draft has no
-- requirements row) is a queue row with a NULL req_id. SQLite cannot drop a NOT
-- NULL constraint in place, so the table is rebuilt with the same columns.
CREATE TABLE notify_queue_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT NOT NULL,
    req_id     TEXT REFERENCES requirements (id),
    subject    TEXT NOT NULL,
    message    TEXT NOT NULL,
    created_at TEXT NOT NULL,
    sent_at    TEXT,
    parts_sent INTEGER NOT NULL DEFAULT 0,
    failed_at  TEXT
);
INSERT INTO notify_queue_new (id, kind, req_id, subject, message, created_at, sent_at, parts_sent, failed_at)
    SELECT id, kind, req_id, subject, message, created_at, sent_at, parts_sent, failed_at FROM notify_queue;
DROP TABLE notify_queue;
ALTER TABLE notify_queue_new RENAME TO notify_queue;
CREATE INDEX notify_queue_subject ON notify_queue (kind, subject, created_at);

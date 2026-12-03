-- D-265: an unanswered hand-off ask is sent again every notify.ask_remind_every.
-- The time and count of the last reminder live on the ask, so a restart neither
-- resets the clock nor sends the same reminder twice.
ALTER TABLE asks ADD COLUMN reminded_at TEXT;
ALTER TABLE asks ADD COLUMN remind_count INTEGER NOT NULL DEFAULT 0;

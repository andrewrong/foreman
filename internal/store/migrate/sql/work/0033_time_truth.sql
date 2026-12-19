-- D-541: the time report tells waiting from running and names why a requirement
-- was held. running_at is the moment a Run went pending -> running (NULL for
-- Runs before this migration: the report says unknown, it does not guess);
-- closed_at is when an ask left 'open' (answered, moot or expired).
ALTER TABLE runs ADD COLUMN running_at TEXT;
ALTER TABLE asks ADD COLUMN closed_at TEXT;

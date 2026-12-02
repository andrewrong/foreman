-- D-199: the notify queue remembers how far a multi-part message got and
-- whether Telegram refused it for good, so neither a retry nor a restart sends
-- a delivered part again or retries a refused message.
ALTER TABLE notify_queue ADD COLUMN parts_sent INTEGER NOT NULL DEFAULT 0;
ALTER TABLE notify_queue ADD COLUMN failed_at TEXT;

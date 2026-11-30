-- D-151: the signature of the last handler error of a step; with counters.tick_errors it tells
-- a second identical error (persisted, replacing the in-memory count of D-149).
ALTER TABLE steps ADD COLUMN last_error TEXT;

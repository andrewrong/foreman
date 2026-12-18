-- D-527: which window or session sent the stored reading, so a window that
-- stops updating can be traced to its sender.
ALTER TABLE model_quota ADD COLUMN source TEXT NOT NULL DEFAULT '';

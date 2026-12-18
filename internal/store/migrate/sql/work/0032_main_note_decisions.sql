-- D-528: a note the owner answers with a button. options is the JSON list of
-- {ID, Label} (NULL for a plain note); answer is the option the owner tapped.
ALTER TABLE main_notes ADD COLUMN options TEXT;
ALTER TABLE main_notes ADD COLUMN answer TEXT;
ALTER TABLE main_notes ADD COLUMN answered_at TEXT;

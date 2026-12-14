-- D-439: the --reason of an owner answer is guidance for the requirement's next
-- coder Run. It lives on the answered ask, so a later answer without a reason
-- replaces it and a restart loses nothing.
ALTER TABLE asks ADD COLUMN guidance TEXT;

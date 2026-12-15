-- D-441: the --reason of `foreman continue` is guidance for the requirement's
-- next coder Run; guidance_at orders it against the answered asks' guidance
-- (D-439), the newest wins.
ALTER TABLE requirements ADD COLUMN guidance TEXT;
ALTER TABLE requirements ADD COLUMN guidance_at TEXT;

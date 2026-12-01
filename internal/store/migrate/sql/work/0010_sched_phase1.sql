-- D-188: requirement-to-requirement prerequisites, a JSON list of {"req","until"} edges (same
-- project) that must be merged before this requirement starts planning or building.
ALTER TABLE requirements ADD COLUMN after TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(after));
-- D-187: when a step began waiting for a slot (queued, or waiting for quota/infra/access); the
-- queue age that priority aging and the dispatch order read. NULL = not waiting, or a step that
-- was already queued before this migration (it then simply does not age).
ALTER TABLE steps ADD COLUMN queued_at TEXT;

-- D-507: the web console's answer, cancel and resume are audited like sync_now.
-- target is the Q-id or requirement id acted on; option the chosen option of an
-- answer; note the owner's own reason text (reason stays the refusal reason).
ALTER TABLE web_audit ADD COLUMN target TEXT NOT NULL DEFAULT '';
ALTER TABLE web_audit ADD COLUMN option TEXT NOT NULL DEFAULT '';
ALTER TABLE web_audit ADD COLUMN note TEXT NOT NULL DEFAULT '';

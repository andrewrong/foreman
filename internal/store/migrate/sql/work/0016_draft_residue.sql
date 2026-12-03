-- D-234: an accepted draft is not pending any more. The intake_drafts row of a requirement that left status
-- draft is removed in the same transaction that moves the requirement (both flows, every submit path); the
-- conversation stays in intake_turns. The first statement clears the residue of earlier acceptances.
DELETE FROM intake_drafts WHERE req_id IN (SELECT id FROM requirements WHERE status <> 'draft');

CREATE TRIGGER intake_draft_accepted AFTER UPDATE OF status ON requirements
WHEN OLD.status = 'draft' AND NEW.status <> 'draft'
BEGIN
    DELETE FROM intake_drafts WHERE req_id = NEW.id;
END;

-- a requirement inserted already submitted (inbox) over a draft row of the same id
CREATE TRIGGER intake_draft_accepted_insert AFTER INSERT ON requirements
WHEN NEW.status <> 'draft'
BEGIN
    DELETE FROM intake_drafts WHERE req_id = NEW.id;
END;

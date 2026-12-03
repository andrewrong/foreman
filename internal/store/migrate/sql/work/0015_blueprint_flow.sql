-- D-223 / D-226: requirements.flow picks the state machine of a requirement. Existing rows are legacy and keep
-- the step tables; blueprint rows keep their whole machine in bp (internal/pipeline/state/blueprint/fx).
ALTER TABLE requirements ADD COLUMN flow TEXT NOT NULL DEFAULT 'legacy' CHECK (flow IN ('legacy', 'blueprint'));
ALTER TABLE requirements ADD COLUMN bp TEXT CHECK (bp IS NULL OR json_valid(bp));

-- the flow is written at creation and never changes (state-machine.yaml blueprint inv9)
CREATE TRIGGER requirements_flow_immutable BEFORE UPDATE OF flow ON requirements
WHEN NEW.flow IS NOT OLD.flow
BEGIN
    SELECT RAISE(ABORT, 'requirements.flow is immutable');
END;

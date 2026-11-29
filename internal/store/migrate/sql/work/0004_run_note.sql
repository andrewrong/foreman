-- E-RUN.note (D-111): the coder result's note (<= 500 chars after D-107),
-- written with the outcome when the result is read; NULL for every other Run.
-- Retry contexts list the last two earlier coder notes of a step.
ALTER TABLE runs ADD COLUMN note TEXT;

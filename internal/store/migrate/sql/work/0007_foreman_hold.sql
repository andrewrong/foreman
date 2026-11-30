-- D-138 2: requirements gains foreman_defect, and requirements.hold gains the
-- value 'foreman' (a requirement waits for a foreman fix).
--
-- SQLite cannot change a CHECK in place, and rebuilding the table fails while
-- foreign keys are enforced (the children reference requirements (id)), so the
-- CHECK text is edited in sqlite_master: the writable_schema variant of the
-- procedure in https://www.sqlite.org/lang_altertable.html ("Making Other Kinds
-- Of Table Schema Changes"). ALTER TABLE ADD COLUMN goes first because it
-- edits the stored text at an offset; writable_schema = RESET (SQLite 3.36)
-- turns the pragma off and reloads the schema, so that this connection sees the
-- edited text too.

-- the foreman defect a hold=foreman requirement waits on (JSON), kept after
-- the resume so that a repeat is recognised
ALTER TABLE requirements ADD COLUMN foreman_defect TEXT CHECK (foreman_defect IS NULL OR json_valid(foreman_defect));

PRAGMA writable_schema = ON;
UPDATE sqlite_master
   SET sql = replace(sql, '''owner'', ''parked''))', '''owner'', ''parked'', ''foreman''))')
 WHERE type = 'table' AND name = 'requirements'
   AND instr(sql, '''owner'', ''parked''))') > 0;
PRAGMA writable_schema = RESET;

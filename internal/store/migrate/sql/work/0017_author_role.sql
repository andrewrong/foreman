-- D-247: runs.role gains 'author' (the test plan stage of a blueprint requirement).
-- The CHECK text is edited in sqlite_master, as in 0007: the table cannot be
-- rebuilt while the children's foreign keys are enforced.

PRAGMA writable_schema = ON;
UPDATE sqlite_master
   SET sql = replace(sql, '''reviewer'', ''rescuer'', ''diagnoser'', ''improver'',', '''reviewer'', ''rescuer'', ''diagnoser'', ''improver'', ''author'',')
 WHERE type = 'table' AND name = 'runs'
   AND instr(sql, '''improver'',') > 0 AND instr(sql, '''author''') = 0;
PRAGMA writable_schema = RESET;

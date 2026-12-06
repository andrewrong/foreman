-- D-282: the test_planning stage and the author role are gone; the coder writes its tests red-green.
-- A blueprint requirement parked in test_planning resumes at queued, whose first dispatch is a coder
-- run (next_session=initial). plan_rounds and author_session stay in the JSON as inert history.
-- runs.role keeps 'author' so old run rows stay valid.
UPDATE requirements
   SET bp = json_set(bp, '$.state', 'queued', '$.next_session', 'initial')
 WHERE bp IS NOT NULL AND json_extract(bp, '$.state') = 'test_planning';

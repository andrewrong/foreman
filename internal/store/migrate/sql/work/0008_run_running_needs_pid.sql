-- D-148: a model-session Run is running only once its launch is confirmed, so
-- status = 'running' needs the pid and start time the launcher recorded.
-- SQLite cannot add a CHECK to an existing table, so triggers refuse the bad
-- state on insert and update; check, ci_watch and merge Runs run in foremand
-- and have no pid, so they are exempt.

-- Rows the old code left running without a launch (the 2026-11-30 drain
-- deadlock) go back to pending; a session that did launch gets its pid and
-- status from the reconciler's next look at its run directory.
UPDATE runs SET status = 'pending'
 WHERE status = 'running' AND role NOT IN ('check', 'ci_watch', 'merge')
   AND (pid IS NULL OR pid_start IS NULL);

CREATE TRIGGER runs_running_needs_pid_insert BEFORE INSERT ON runs
WHEN NEW.status = 'running' AND NEW.role NOT IN ('check', 'ci_watch', 'merge') AND (NEW.pid IS NULL OR NEW.pid_start IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'runs: status running needs pid and pid_start (D-148)');
END;

CREATE TRIGGER runs_running_needs_pid_update BEFORE UPDATE ON runs
WHEN NEW.status = 'running' AND NEW.role NOT IN ('check', 'ci_watch', 'merge') AND (NEW.pid IS NULL OR NEW.pid_start IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'runs: status running needs pid and pid_start (D-148)');
END;

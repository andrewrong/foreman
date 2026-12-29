package check

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// AcceptanceItem is one acceptance item the program executes (D-238): a
// verify=test|command item whose verify_detail is a shell command.
type AcceptanceItem struct{ ID, Command string }

// acceptanceWrap runs the item's command in sh and prints its exit code, so a
// failing item's log tail says how it ended.
const acceptanceWrap = `sh -c "$1"; c=$?; echo "[acceptance exit $c]"; exit $c`

// runAcceptance executes every item on the head after L0 passed (D-238). It
// reuses runL0 with the item's command as the only L0 command, so the sandbox,
// environment, timeout and log redaction are the L0 script's. The first
// failing item fails the check with the failing test "acceptance-<id>" and the
// command's tail; an infra event is returned as it is. On success the event is
// check_pass whose Note records each item's result for the run.
// Items with the same command text run it once and share the result and its
// log; a failure names them all (D-689).
func runAcceptance(ctx context.Context, env Env, j l0Job, items []AcceptanceItem) (model.Event, error) {
	var note []string
	sharing := map[string][]string{} // command text -> the items that use it
	for _, it := range items {
		sharing[it.Command] = append(sharing[it.Command], it.ID)
	}
	passed := map[string]bool{}
	for _, it := range items {
		ids := strings.Join(sharing[it.Command], ", ")
		shared, logFile := len(sharing[it.Command]) > 1, "acceptance-"+filepath.Base(sharing[it.Command][0])+".log"
		record := func() {
			note = append(note, model.AcceptancePassNote(it.ID))
			if shared {
				note = append(note, it.ID+" ran once with "+ids+" (log "+logFile+")")
			}
		}
		if passed[it.Command] {
			record()
			continue
		}
		aj := j
		cmd, log := it.Command, ""
		aj.Log = &log // D-272, D-644: read which tests a name selector really ran
		if len(model.GoRunPatterns(cmd)) > 0 {
			cmd = traceGoTests(cmd)
		}
		aj = acceptanceJob(aj, [][]string{{"sh", "-c", acceptanceWrap, "acceptance", cmd}})
		aj.Nice = false // a command that cannot start is the item's failure, not the environment's
		where := ""     // names the shared log in a failure
		if shared {
			aj.LogFile, where = logFile, "log "+logFile+"\n"
		}
		ev, err := runL0(ctx, env, aj)
		if err != nil || ev.Name != model.EventCheckFail {
			if err == nil && ev.Name == model.EventCheckPass {
				if flag, miss := model.Unmatched(it.Command, log); len(miss) > 0 {
					ev.Name = model.EventCheckFail
					ev.FailingTests = acceptanceTests(sharing[it.Command])
					ev.Mechanical = true
					ev.LogTail = logTail(fmt.Sprintf("acceptance %s failed: %s\n%sexit 0, but %s\n"+
						"A %s pattern that matches no test passes vacuously.\n%s",
						ids, it.Command, where, noMatch(flag+" "+strings.Join(miss, ", "), miss), flag, env.redact(log)))
					return ev, nil
				}
				record()
				passed[it.Command] = true
				continue
			}
			return ev, err
		}
		ev.FailingTests = acceptanceTests(sharing[it.Command])
		ev.LogTail = logTail(fmt.Sprintf("acceptance %s failed: %s\n%s%s%s", ids, it.Command, where, pytestNoMatch(it.Command, ev.LogTail)+programMissing(it.Command, ev.LogTail), ev.LogTail))
		ev.Mechanical = pytestNoMatch(it.Command, ev.LogTail) != ""
		return ev, nil
	}
	return model.Event{Name: model.EventCheckPass, Head: j.Head, Note: model.AcceptanceNotePrefix + strings.Join(note, "; ")}, nil
}

// acceptanceTests are the failing test names of the items ids.
func acceptanceTests(ids []string) []string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = "acceptance-" + id
	}
	return names
}

// acceptanceJob derives the job that runs one acceptance command from L0's job
// j (D-322). With language profiles it keeps them, so runL0 plans the very
// same prepare steps (install, linking, skip-if-linked) over every detected
// root as it does for L0, then keeps only those and runs the command; without
// profiles (legacy commands) there is nothing to prepare and the command is
// the only L0 command. The log goes to its own file.
func acceptanceJob(j l0Job, cmds [][]string) l0Job {
	j.Route, j.Failures, j.Failed, j.Files, j.HaveFiles = nil, nil, nil, nil, false
	j.LogFile = AcceptanceLogFile
	if len(j.Profiles) == 0 {
		j.Commands, j.Override = cmds, nil
		return j
	}
	j.Commands, j.PrepareOnly, j.Extra, j.All = nil, true, cmds, true
	return j
}

// noMatch is the finding for a selector that selected no test (D-302): it
// names the selector and the tests the coder has to write.
func noMatch(selector string, names []string) string {
	n := strings.Join(names, ", ")
	return fmt.Sprintf("no test matches %s; name your test %s so the command selects it (or fix the acceptance selector).", selector, n)
}

// pytestNoMatch is the finding line for a pytest -k command that exited 5
// (nothing collected), or "" for any other failure.
func pytestNoMatch(cmd, tail string) string {
	k := model.PytestK(cmd)
	if k == "" || !strings.Contains(tail, "[acceptance exit 5]") {
		return ""
	}
	return "pytest exit 5: " + noMatch("-k "+k, model.SelectedTests(cmd)) + "\n"
}

// programMissing is the finding line for an acceptance command that exited 127
// because a program it starts is not on the check PATH (D-309): the acceptance
// item is wrong for this environment, not the code; or "" for any other
// failure. It names the programs the log reports as not found.
func programMissing(cmd, tail string) string {
	if !strings.Contains(tail, "[acceptance exit 127]") || !strings.Contains(tail, "not found") {
		return ""
	}
	var names []string
	for _, p := range model.AcceptancePrograms(cmd) {
		if strings.Contains(tail, p+": ") || strings.Contains(tail, p+":") {
			names = append(names, p)
		}
	}
	which := "a program it starts"
	if len(names) > 0 {
		which = strings.Join(names, ", ")
	}
	return fmt.Sprintf("exit 127: the acceptance command itself references %s, which is not on the check PATH (command not found). "+
		"This is a spec or environment problem, not a code failure: the item's verify_detail needs the project's runner (for example `uv run pytest`) or the tool must be added to the check environment.\n", which)
}

// CIItem is a verify=ci item (D-296): judged by its CI jobs, never run here.
type CIItem struct {
	ID   string
	Jobs []string
}

// deferredNote appends "<id> deferred to CI (<jobs>)" per CI item to the note.
func deferredNote(note string, items []CIItem) string {
	if len(items) == 0 {
		return note
	}
	s := note + "; acceptance deferred to CI:"
	for _, it := range items {
		s += " " + it.ID + " deferred to CI (" + strings.Join(it.Jobs, ", ") + ");"
	}
	return strings.TrimPrefix(strings.TrimSuffix(s, ";"), "; ")
}

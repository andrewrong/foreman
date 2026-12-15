package window

import (
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/prompts"
)

const openNotes = "#3  2026-12-11 09:30  来自 optdesk\n    foreman status hangs after a restart"

// The main window is shown the notes left while it was closed, on a fresh open
// and on -c alike; a requirement window is not (D-378).
// test:main-window-shows-open-notes (D-378)
func TestMainWindowShowsOpenNotes(t *testing.T) {
	r := newRig(t)
	const session = "0a1b2c3d-0000-4000-8000-0123456789ab"
	calls := 0
	r.notes = func() (string, error) { calls++; return openNotes, nil }
	r.ok("add", "main")
	r.write(r.win("main", "session"), session+"\n")
	for _, args := range [][]string{{"_exec", "main"}, {"_exec", "main", "-c"}} {
		r.ok(args...)
		prompt := r.flag("--append-system-prompt")
		if !strings.Contains(prompt, openNotes) || !strings.Contains(prompt, "note done") {
			t.Errorf("%v: the main prompt does not carry the open notes:\n%s", args, prompt)
		}
	}
	if calls != 2 {
		t.Errorf("notes read %d times", calls)
	}

	r.ok("add", "p0-req")
	calls = 0
	r.ok("_exec", "p0-req")
	if calls != 0 || strings.Contains(r.flag("--append-system-prompt"), "hangs after a restart") {
		t.Errorf("a requirement window was shown main's notes (reads %d)", calls)
	}
}

// Nothing open adds nothing; a daemon that cannot be asked does not stop main
// from opening, but main is told to look itself (D-378).
// test:main-window-notes-unavailable (D-378)
func TestMainWindowNotesUnavailable(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.notes = func() (string, error) { return "", nil }
	r.ok("_exec", "main")
	if strings.Contains(r.flag("--append-system-prompt"), "Open notes") {
		t.Error("an empty note list added a section")
	}
	r.notes = func() (string, error) { return "", errors.New("the daemon is not running") }
	r.ok("_exec", "main")
	prompt := r.flag("--append-system-prompt")
	if !strings.Contains(prompt, "note list") || !strings.Contains(prompt, "the daemon is not running") {
		t.Errorf("an unreadable note list is not reported:\n%s", prompt)
	}
}

// D-445: a requirement window's rules show the foreman prod subcommands,
// rendered from the one list the CLI usage uses.
// test:prod-usage-in-window-rules
func TestProdUsageInWindowRules(t *testing.T) {
	r := newRig(t)
	r.prod = append(prompts.DefaultProdCommands(), prompts.ProdCommand{Usage: "frobnicate <thing>", Help: "does a new read"})
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	prompt := r.flag("--append-system-prompt")
	for _, want := range []string{"frobnicate <thing>", "http <service> [<path>]", `sql <db> "<SELECT>"`, "log <service>"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the window rules do not show %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "{prod}") {
		t.Error("the placeholder was not rendered")
	}
}

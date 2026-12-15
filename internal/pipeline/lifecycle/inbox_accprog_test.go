package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func accProgDraft(id, cmd string) map[string]any {
	d := inboxDraft(id, "s")
	a := d["spec"].(map[string]any)["outcome"].([]any)[0].(map[string]any)
	a["verify"], a["verify_detail"] = "command", cmd
	return d
}

// test:inbox-rejects-acceptance-program-missing (D-309): a draft whose command
// item starts a program the check environment cannot resolve is rejected with
// E-ACC.cmd_missing, naming the item and the program and suggesting the
// project's runner; programs that resolve (and builtins) pass; the probe is
// asked once per draft with the project and only the extracted programs; an
// unreachable environment does not reject and CheckDraftNotes says it was skipped.
func TestInboxRejectsAcceptanceProgramMissing(t *testing.T) {
	e := newInboxEnv(t)
	var asked [][]string
	e.s.d.ProgramProbe = func(_ context.Context, project string, progs []string) ([]string, error) {
		if project != "p" {
			t.Errorf("probe asked for project %q, want p", project)
		}
		asked = append(asked, progs)
		var miss []string
		for _, p := range progs {
			if p == "pytest" {
				miss = append(miss, p)
			}
		}
		return miss, nil
	}
	ctx := context.Background()
	putInbox(t, e.home, "bad.json", accProgDraft("R-p-1", "cd pyside && pytest tests -k x"))
	putInbox(t, e.home, "ok.json", accProgDraft("R-p-2", "cd pyside && uv run pytest tests -k x"))
	for range 2 {
		if _, err := e.s.Inbox(ctx); err != nil {
			t.Fatal(err)
		}
	}
	txt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "bad.json.err.txt"))
	if err != nil {
		t.Fatalf("draft not rejected: %v", err)
	}
	for _, want := range []string{"E-ACC.cmd_missing", "A1", `"pytest"`, "uv run"} {
		if !strings.Contains(string(txt), want) {
			t.Errorf("rejection lacks %q: %s", want, txt)
		}
	}
	var n int
	e.row(`SELECT COUNT(*) FROM requirements WHERE id = 'R-p-2'`, &n)
	if n != 1 {
		t.Errorf("uv run draft was not submitted")
	}
	if len(asked) == 0 || strings.Join(asked[0], ",") != "pytest" {
		t.Errorf("probe asked %v, want [pytest] first", asked)
	}

	// Environment not reachable: not rejected, and the check says it skipped.
	e.s.d.ProgramProbe = func(context.Context, string, []string) ([]string, error) {
		return nil, errors.New("no checkout yet")
	}
	raw, _ := json.Marshal(accProgDraft("R-p-3", "pytest tests"))
	problems, notes := e.s.CheckDraftNotes(ctx, raw)
	if len(problems) != 0 {
		t.Errorf("unreachable environment rejected: %v", problems)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "acceptance command programs") || !strings.Contains(notes[0], "no checkout yet") {
		t.Errorf("notes = %v, want a skipped note with the reason", notes)
	}
	// No probe at all: skipped too.
	e.s.d.ProgramProbe = nil
	problems, notes = e.s.CheckDraftNotes(ctx, raw)
	if len(problems) != 0 || len(notes) != 1 {
		t.Errorf("no probe: problems %v notes %v", problems, notes)
	}
}

// test:inbox-acceptance-command-parse (D-451): a draft is checked from a real
// shell parse. Legal shell with redirections and substitutions is not read as
// commands named "1" or "$(git"; a missing program inside $(...) is still
// E-ACC.cmd_missing; a line that does not parse is E-ACC.cmd_parse with the
// parser's reason, never a fake missing command.
func TestInboxAcceptanceCommandParse(t *testing.T) {
	e := newInboxEnv(t)
	var asked [][]string
	e.s.d.ProgramProbe = func(_ context.Context, _ string, progs []string) ([]string, error) {
		asked = append(asked, progs)
		var miss []string
		for _, p := range progs {
			if p == "nonexistentcmd" {
				miss = append(miss, p)
			}
		}
		return miss, nil
	}
	ctx := context.Background()
	check := func(cmd string) []string {
		raw, _ := json.Marshal(accProgDraft("R-p-1", cmd))
		problems, _ := e.s.CheckDraftNotes(ctx, raw)
		return problems
	}
	for _, ok := range []string{"go test ./... -v 2>&1 | grep PASS", "n=$(cat $(git ls-files '*.go') | wc -l)"} {
		if p := check(ok); len(p) != 0 {
			t.Errorf("%q rejected: %v", ok, p)
		}
	}
	if len(asked) == 0 || strings.Join(asked[0], ",") != "go,grep" {
		t.Errorf("probe asked %v, want [go grep] first", asked)
	}
	p := strings.Join(check("n=$(nonexistentcmd x)"), "\n")
	if !strings.Contains(p, "E-ACC.cmd_missing") || !strings.Contains(p, `"nonexistentcmd"`) {
		t.Errorf("missing program in $(...) not flagged: %s", p)
	}
	p = strings.Join(check("echo 'oops"), "\n")
	if !strings.Contains(p, "E-ACC.cmd_parse") || !strings.Contains(p, "A1") || strings.Contains(p, "cmd_missing") {
		t.Errorf("unparseable line: %s", p)
	}
}

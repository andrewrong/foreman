package main

import (
	"strings"
	"testing"
)

// accDraft is a draft whose A1 acceptance command is cmd.
func accDraft(t *testing.T, cmd string) string {
	t.Helper()
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-1"
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["id"] == "A1" {
			o["verify"], o["verify_detail"] = "command", cmd
		} else if o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	return writeDraft(t, t.TempDir(), "acc.json", m)
}

// test:draft-check-skips-acceptance-program-probe (D-309): the command line has
// no check sandbox, so it cannot resolve the programs of a command item; it
// does not reject and prints that the check was skipped, naming the programs.
// A command with only builtins has nothing to skip.
func TestDraftCheckSkipsAcceptanceProgramProbe(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	code, out, _ := draftCheck(t, accDraft(t, "cd pyside && nosuchprog-zz tests"))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("a skipped check must not block: code %d, stdout %q", code, out)
	}
	for _, want := range []string{"skipped: acceptance command programs", "nosuchprog-zz"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	code, out, _ = draftCheck(t, accDraft(t, "cd sub && test -f x && true"))
	if code != 0 || strings.Contains(out, "acceptance command programs") {
		t.Errorf("builtins only: code %d, stdout %q", code, out)
	}
}

// The hint of E-ACC.cmd_missing names the way out.
func TestDraftHintAcceptanceCmdMissing(t *testing.T) {
	h := draftHint(`outcome A1: E-ACC.cmd_missing: "pytest" is not on the check PATH`)
	if !strings.Contains(h, "uv run") || strings.Contains(h, "entities.yaml") {
		t.Errorf("hint = %q", h)
	}
}

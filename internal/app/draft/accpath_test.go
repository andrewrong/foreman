package draft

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

// test:draft-check-skips-acceptance-program-probe (D-309, amended by D-420):
// without a project to resolve from the draft's req_id there is no repository to
// check out, so nothing runs; the check says so, naming why, and does not reject.
func TestDraftCheckSkipsAcceptanceProgramProbe(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	code, out, _ := draftCheck(t, accDraft(t, "cd pyside && nosuchprog-zz tests"))
	if code != 0 || !strings.Contains(out, ": ok") {
		t.Fatalf("a skipped check must not block: code %d, stdout %q", code, out)
	}
	for _, want := range []string{"skipped: acceptance commands were not run", "FOREMAN_HOME"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
}

// The hint of E-ACC.cmd_missing names the way out.
func TestDraftHintAcceptanceCmdMissing(t *testing.T) {
	h := draftHint(`outcome A1: E-ACC.cmd_missing: "pytest" is not on the check PATH`)
	if !strings.Contains(h, "uv run") || strings.Contains(h, "entities.yaml") {
		t.Errorf("hint = %q", h)
	}
}

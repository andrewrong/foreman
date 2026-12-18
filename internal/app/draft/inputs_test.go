package draft

import (
	"strings"
	"testing"
)

func externalParseDraft(t *testing.T) map[string]any {
	t.Helper()
	m := skillExample(t, "example-draft.json")
	sp := m["spec"].(map[string]any)
	sp["title"] = "Read the quota of the usage tool"
	sp["goal"] = "Parse the output of the usagetool status command so the dashboard shows the remaining quota."
	sp["change"] = []any{"Parse the stdout of `usagetool status --json` into a quota struct."}
	return m
}

// test:draft-check-warns-external-input-without-samples (D-522): a draft that says it parses
// an external tool's output but carries no samples is accepted with a warning
// telling the window to capture one; a plain draft gets none.
func TestDraftCheckWarnsExternalInputWithoutSamples(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "parse.json", externalParseDraft(t)))
	if code != 0 || !strings.Contains(out, "warning:") || !strings.Contains(out, "inputs") {
		t.Fatalf("want exit 0 and an inputs warning: code %d, %q", code, out)
	}
	code, out, _ = draftCheck(t, writeDraft(t, t.TempDir(), "plain.json", skillExample(t, "example-draft.json")))
	if code != 0 || strings.Contains(out, "warning:") {
		t.Fatalf("a draft without external input must not warn: code %d, %q", code, out)
	}
}

func TestDraftCheckNoInputWarningWithSamples(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := externalParseDraft(t)
	m["inputs"] = skillExample(t, "example-with-inputs.json")["inputs"]
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "parse.json", m))
	if code != 0 || strings.Contains(out, "warning:") {
		t.Fatalf("samples attached, no warning expected: code %d, %q", code, out)
	}
}

// test:draft-input-without-sample-rejected (D-522): draft check and draft
// submit both reject an input with neither sample nor reason, with a hint, and
// submit delivers nothing.
func TestDraftInputWithoutSampleRejected(t *testing.T) {
	e := newSubmitEnv(t)
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-1"
	m["inputs"] = []any{map[string]any{"name": "usage", "kind": "cli", "source": "usagetool status"}}
	p := writeDraft(t, t.TempDir(), "noinput.json", m)
	code, out, _ := draftCheck(t, p)
	if code != 1 || !strings.Contains(out, "E-SPEC.input.sample") || !strings.Contains(out, "hint: ") || strings.Contains(out, "hint: see skills") {
		t.Fatalf("check: code %d, %q", code, out)
	}
	code, out = e.submit(p)
	if code != 1 || !strings.Contains(out, "E-SPEC.input.sample") {
		t.Fatalf("submit: code %d, %q", code, out)
	}
	if got := e.pending(); len(got) != 0 {
		t.Fatalf("an invalid draft was delivered: %v", got)
	}
}

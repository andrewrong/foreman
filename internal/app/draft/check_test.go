package draft

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

func skillExample(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "skills", "foreman-submit", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeDraft(t *testing.T, dir, name string, m map[string]any) string {
	t.Helper()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	testkit.WriteFile(t, p, string(raw))
	return p
}

func draftCheck(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(testJudge, os.Getenv("FOREMAN_HOME"), newAccFake(t).acc, append([]string{"check"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

// The skill's own examples pass the inbox's validation, and the checker says
// which checks it could not run without FOREMAN_HOME.
func TestDraftCheckSkillExamples(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	dir := filepath.Join("..", "..", "..", "skills", "foreman-submit")
	code, out, errb := draftCheck(t, filepath.Join(dir, "example-draft.json"), filepath.Join(dir, "example-single-step.json"))
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(out+errb, "skipped") || !strings.Contains(out+errb, "req_id") {
		t.Errorf("no note on the skipped req_id checks: %q %q", out, errb)
	}
}

func TestDraftCheckGoalTooLong(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := skillExample(t, "example-draft.json")
	m["spec"].(map[string]any)["goal"] = strings.Repeat("g", 501)
	p := writeDraft(t, t.TempDir(), "long.json", m)
	code, out, _ := draftCheck(t, p)
	if code != 1 || !strings.Contains(out, "E-SPEC.goal.max_len") || !strings.Contains(out, "hint:") || !strings.Contains(out, "long.json") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}

func TestDraftCheckEARSError(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := skillExample(t, "example-draft.json")
	m["spec"].(map[string]any)["outcome"].([]any)[0].(map[string]any)["ears"] = "the system is nice"
	p := writeDraft(t, t.TempDir(), "ears.json", m)
	code, out, _ := draftCheck(t, p)
	if code != 1 || !strings.Contains(out, "E-ACC.ears.rule") || !strings.Contains(out, "hint:") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}

func TestDraftCheckUsageAndIOErrors(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	if code, _, errb := draftCheck(t); code != 2 || !strings.Contains(errb, "usage") {
		t.Errorf("no files: code %d, stderr %q", code, errb)
	}
	if code, _, errb := draftCheck(t, filepath.Join(t.TempDir(), "missing.json")); code != 2 || errb == "" {
		t.Errorf("missing file: code %d, stderr %q", code, errb)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := draftCheck(t, bad); code != 1 || !strings.Contains(out, "draft.json") {
		t.Errorf("bad json: code %d, stdout %q", code, out)
	}
}

// A draft that only adds tests for behaviour that already shipped cannot go
// red first: draft check warns (exit 0, the draft is still valid) and says why
// and what to do instead.
func TestDraftCheckWarnsTestsOnly(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := skillExample(t, "example-draft.json")
	sp := m["spec"].(map[string]any)
	sp["title"] = "Add tests for the summary CSV route"
	sp["goal"] = "The CSV route already shipped in #4489; add tests for it so the behaviour is covered."
	sp["change"] = []any{"Add route tests in internal/api/summary_test.go."}
	p := writeDraft(t, t.TempDir(), "testsonly.json", m)
	code, out, _ := draftCheck(t, p)
	if code != 0 {
		t.Fatalf("a warning must not block: code %d, stdout %q", code, out)
	}
	for _, want := range []string{"testsonly.json", "warning:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if !strings.Contains(out, ": ok") {
		t.Errorf("a warned draft is still ok: %q", out)
	}
}

func TestDraftCheckWarnsTestFilesOnlyTouches(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := skillExample(t, "example-single-step.json")
	m["single_step"].(map[string]any)["touches"] = []any{"internal/api/summary_test.go"}
	p := writeDraft(t, t.TempDir(), "touches.json", m)
	code, out, _ := draftCheck(t, p)
	if code != 0 || !strings.Contains(out, "warning:") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}

// Ordinary requirements with new behaviour are never warned, even when they
// mention tests or already-shipped things in passing.
func TestDraftCheckNoWarningForNewBehavior(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	dir := filepath.Join("..", "..", "..", "skills", "foreman-submit")
	code, out, _ := draftCheck(t, filepath.Join(dir, "example-draft.json"), filepath.Join(dir, "example-single-step.json"))
	if code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("examples warned: code %d, stdout %q", code, out)
	}
	m := skillExample(t, "example-draft.json")
	sp := m["spec"].(map[string]any)
	sp["goal"] = "Add tests alongside a new CSV export: the route is not shipped yet, and the old JSON route (already shipped) stays."
	p := writeDraft(t, t.TempDir(), "mixed.json", m)
	code, out, _ = draftCheck(t, p)
	if code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("new-behavior draft warned: code %d, stdout %q", code, out)
	}
	m = skillExample(t, "example-single-step.json")
	m["single_step"].(map[string]any)["touches"] = []any{"internal/api", "internal/api/summary_test.go"}
	p = writeDraft(t, t.TempDir(), "both.json", m)
	if code, out, _ = draftCheck(t, p); code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("code + test touches warned: code %d, stdout %q", code, out)
	}
}

// With a home the req_id prefix is judged against config/projects, as the inbox
// does, and nothing is written there.
func TestDraftCheckReqIDPrefixFromConfig(t *testing.T) {
	home := configHome(t, plainProjectTOML)
	t.Setenv("FOREMAN_HOME", home)
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-stranger-1"
	p := writeDraft(t, t.TempDir(), "id.json", m)
	code, out, _ := draftCheck(t, p)
	if code != 1 || !strings.Contains(out, `must start with "R-foreman-"`) {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	m["req_id"] = "R-foreman-1"
	p = writeDraft(t, t.TempDir(), "ok.json", m)
	code, out, errb := draftCheck(t, p)
	if code != 0 || !strings.Contains(out+errb, "req_id reuse") {
		t.Fatalf("code %d, stdout %q, stderr %q (no database: reuse check must be reported skipped)", code, out, errb)
	}
	for _, sub := range []string{"inbox", "db"} {
		if _, err := os.Stat(filepath.Join(home, sub)); err == nil {
			t.Errorf("draft check created %s in the home", sub)
		}
	}
}

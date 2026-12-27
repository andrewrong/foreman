package draft

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const bundleHint = "one bundle"

// chained writes R-foreman-2 after the prerequisite, with the assumptions.
func chained(t *testing.T, prereq string, assumptions ...string) string {
	t.Helper()
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-2"
	m["after"] = model.AfterOf([]string{prereq})
	if assumptions != nil {
		m["assumptions"] = assumptions
	}
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	return writeDraft(t, t.TempDir(), "chained.json", m)
}

// test:draft-check-warns-after-unstarted (D-638): a plain draft chained after a
// requirement that has not started coding is told the two could be one bundle,
// unless an assumption says why they are separate; the exit code and the inbox
// do not change.
func TestDraftCheckWarnsAfterUnstarted(t *testing.T) {
	e := newSubmitEnv(t)
	e.accept("R-foreman-1", "internal/api")
	check := func(name string, warns bool, file string) {
		t.Helper()
		code, out, _ := draftCheck(t, file)
		if code != 0 {
			t.Errorf("%s: a warning must not block: code %d, %q", name, code, out)
		}
		if got := strings.Contains(out, bundleHint); got != warns {
			t.Errorf("%s: bundle warning %v, want %v: %q", name, got, warns, out)
		}
		if warns && (!strings.Contains(out, "warning:") || !strings.Contains(out, "R-foreman-1") || !strings.Contains(out, "独立提交：")) {
			t.Errorf("%s: warning lacks the prerequisite or the prefix: %q", name, out)
		}
	}
	check("unstarted", true, chained(t, "R-foreman-1"))
	check("other assumption", true, chained(t, "R-foreman-1", "字段总是存在"))
	check("empty reason", true, chained(t, "R-foreman-1", "独立提交：  "))
	check("reason given", false, chained(t, "R-foreman-1", "字段总是存在", "独立提交：前一个要先上线才能做这个"))

	bundle := skillExample(t, "example-bundle.json")
	bundle["req_id"], bundle["after"] = "R-foreman-2", model.AfterOf([]string{"R-foreman-1"})
	if _, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "bundle.json", bundle)); strings.Contains(out, bundleHint) {
		t.Errorf("a bundle is not told to become one: %q", out)
	}

	if code, out := e.submit(chained(t, "R-foreman-1")); code != 0 || !strings.Contains(out, bundleHint) {
		t.Fatalf("submit warns and delivers: code %d, %q", code, out)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.home, "inbox", "done", "R-foreman-2.json")); err != nil {
		t.Fatalf("the inbox must accept the warned draft: %v", err)
	}

	again := chained(t, "R-foreman-1")
	e.exec(`INSERT INTO runs (id, req_id, role, spec_version, dir, config_rev, started_at) VALUES ('r1', 'R-foreman-1', 'coder', 1, 'd', 1, '2027-01-15T00:00:00Z')`)
	if _, out, _ := draftCheck(t, again); strings.Contains(out, bundleHint) {
		t.Errorf("coding has started: %q", out)
	}
	e.exec(`DELETE FROM runs WHERE id = 'r1'`)
	e.exec(`INSERT INTO pull_requests (req_id, head_branch, state) VALUES ('R-foreman-1', 'foreman/R-foreman-1', 'merged')`)
	if _, out, _ := draftCheck(t, again); strings.Contains(out, bundleHint) {
		t.Errorf("merged: %q", out)
	}
}

// A prerequisite still in the inbox has not started either.
func TestDraftCheckWarnsAfterPending(t *testing.T) {
	e := newSubmitEnv(t)
	if code, out := e.submit(draftFile(t, "R-foreman-1", []string{"internal/api"})); code != 0 {
		t.Fatalf("code %d, %q", code, out)
	}
	if _, out, _ := draftCheck(t, chained(t, "R-foreman-1")); !strings.Contains(out, bundleHint) || !strings.Contains(out, "R-foreman-1") {
		t.Errorf("no warning for a pending prerequisite: %q", out)
	}
}

// test:draft-check-warns-many-parts (D-638): a bundle of more than 4 parts is
// accepted with a suggestion to use fewer.
func TestDraftCheckWarnsManyParts(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	for n, warns := range map[int]bool{4: false, 5: true} {
		m := skillExample(t, "example-bundle.json")
		var parts []any
		for range n {
			parts = append(parts, m["parts"].([]any)[0])
		}
		m["parts"] = parts
		code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "bundle.json", m))
		if got := strings.Contains(out, "warning: the bundle has 5 parts"); code != 0 || got != warns {
			t.Errorf("%d parts: code %d, want warning %v: %q", n, code, warns, out)
		}
	}
}

// Fields of a draft body written beside `parts` would be dropped silently, so
// draft check refuses them (D-638).
func TestDraftCheckRejectsOuterBundleBody(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	m := skillExample(t, "example-bundle.json")
	m["assumptions"] = []any{"独立提交：x"}
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "bundle.json", m))
	if code != 1 || !strings.Contains(out, "assumptions: 包草稿的外层不写 assumptions") {
		t.Errorf("code %d, %q", code, out)
	}
}

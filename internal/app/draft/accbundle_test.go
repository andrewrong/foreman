package draft

import (
	"strings"
	"testing"
)

// bundleExample is the skill's bundle example with the project's req_id and
// every command acceptance reduced to "true", so it runs on any checkout.
func bundleExample(t *testing.T) map[string]any {
	t.Helper()
	m := skillExample(t, "example-bundle.json")
	m["req_id"] = "R-foreman-1"
	for _, p := range m["parts"].([]any) {
		for _, o := range p.(map[string]any)["spec"].(map[string]any)["outcome"].([]any) {
			if o := o.(map[string]any); o["verify"] == "command" {
				o["verify_detail"] = "true"
			}
		}
	}
	return m
}

// test:draft-check-acceptance-bundle-part-prefix (D-593 4): the acceptance ids
// of different parts both start at A1, so draft check names the part in front
// of each acceptance line of a bundle; a plain draft's lines have no prefix.
func TestDraftCheckAcceptanceBundlePartPrefix(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	m := bundleExample(t)
	code, out, _ := f.check(t, writeDraft(t, t.TempDir(), "bundle.json", m))
	if code != 0 {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	for _, want := range []string{": 部分 1：acceptance A1: passes", ": 部分 2：acceptance A1: passes"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	_, plain, _ := f.check(t, accDraft(t, "true"))
	if strings.Contains(plain, "部分") || !strings.Contains(plain, ": acceptance A1: passes") {
		t.Errorf("a plain draft's acceptance line changed: %q", plain)
	}
}

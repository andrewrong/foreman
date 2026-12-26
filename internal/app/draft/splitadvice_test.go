package draft

import (
	"fmt"
	"strings"
	"testing"
)

// oversize makes a draft body (a plain draft or a bundle part) break the three
// size limits at once: 9 acceptance items, 3 layers, 950 lines.
func oversize(body map[string]any) {
	var outcome []any
	for i := 1; i <= 9; i++ {
		outcome = append(outcome, map[string]any{"id": fmt.Sprintf("A%d", i), "ears": "系统应当记录结果",
			"verify": "reading", "verify_detail": "read the diff"})
	}
	body["spec"].(map[string]any)["outcome"] = outcome
	body["layers"], body["est_lines"] = []any{"data", "api", "page"}, 950
}

// test:draft-check-oversized-names-bundle (D-630): the size rejections of an
// ordinary draft name the bundle as the alternative to several requirements;
// those of a bundle part ask for more parts of the same bundle.
func TestDraftCheckOversizedNamesBundle(t *testing.T) {
	t.Setenv("FOREMAN_HOME", "")
	plain := skillExample(t, "example-draft.json")
	oversize(plain)
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "plain.json", plain))
	for _, want := range []string{
		"验收项 9 > 8（拆分准则 b）：请拆成多个需求（或用 parts 打成一个包），每个不超过 8 条",
		"层数 3 > 2（拆分准则 c）：触及 data、api、page；请按层拆成多个需求（或用 parts 打成一个包）",
		"估计行数 950 > 800（拆分准则 f）：请拆成多个需求（或用 parts 打成一个包）后重新提交，不会自动拆分",
	} {
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("code %d, plain draft lacks %q in:\n%s", code, want, out)
		}
	}

	bundle := skillExample(t, "example-bundle.json")
	oversize(bundle["parts"].([]any)[1].(map[string]any))
	code, out, _ = draftCheck(t, writeDraft(t, t.TempDir(), "bundle.json", bundle))
	for _, want := range []string{
		"部分 2：验收项 9 > 8（拆分准则 b）：请把这个部分拆成同一个包里的更多部分，每个不超过 8 条",
		"部分 2：层数 3 > 2（拆分准则 c）：触及 data、api、page；请按层把这个部分拆成同一个包里的更多部分",
		"部分 2：估计行数 950 > 800（拆分准则 f）：请把这个部分拆成同一个包里的更多部分后重新提交，不会自动拆分",
	} {
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("code %d, bundle part lacks %q in:\n%s", code, want, out)
		}
	}
	if strings.Contains(out, "打成一个包") {
		t.Errorf("a part is told to make a bundle:\n%s", out)
	}
}

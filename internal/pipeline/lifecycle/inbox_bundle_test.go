package lifecycle

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// bundleInboxDraft is a bundle of two parts (D-593 1): the outer level has the
// bundle fields only, each part is the body of an ordinary draft.
func bundleInboxDraft(reqID string) map[string]any {
	part := func(title, module string) map[string]any {
		p := inboxDraft(reqID, "m")
		for _, k := range []string{"schema_version", "req_id", "ready"} {
			delete(p, k)
		}
		sp := p["spec"].(map[string]any)
		sp["title"], sp["current"] = title, []any{map[string]any{"module": module}}
		return p
	}
	return map[string]any{"schema_version": 1, "req_id": reqID, "ready": true, "open_questions": []any{},
		"parts": []any{part("part one", "calc"), part("part two", "api")}}
}

// A bundle in the inbox becomes one submitted blueprint requirement: its spec
// top level is part 1, Spec.Parts holds both parts, the branch is the one
// requirement's branch, and the file ends in done/ (D-593 2, 5).
func TestInboxSubmitsBundle(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	putInbox(t, e.home, "bundle.json", bundleInboxDraft("R-p-1"))
	if handled, err := e.s.Inbox(context.Background()); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	var status, branch, flow, raw string
	e.row(`SELECT status, branch, flow, spec FROM requirements WHERE id = 'R-p-1'`, &status, &branch, &flow, &raw)
	var sp model.Spec
	if err := json.Unmarshal([]byte(raw), &sp); err != nil {
		t.Fatal(err)
	}
	if status != "submitted" || branch != "foreman/R-p-1" || flow != "blueprint" || sp.Title != "part one" || len(sp.Parts) != 2 || sp.Parts[1].Title != "part two" {
		t.Errorf("row: %s %s %s title %q parts %d", status, branch, flow, sp.Title, len(sp.Parts))
	}
	if n := e.count(`SELECT COUNT(*) FROM requirements`); n != 1 {
		t.Errorf("a bundle is one requirement, got %d", n)
	}
	if got := listDir(t, filepath.Join(InboxDir(e.home), "done")); !strings.Contains(got, "bundle.json") {
		t.Errorf("done/ holds %q", got)
	}
}

// A bad part rejects the whole bundle with a "部分 k：" message in the owner's
// .err.txt, and nothing is stored (D-593 4).
func TestInboxRejectsBundlePart(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	d := bundleInboxDraft("R-p-1")
	d["parts"].([]any)[1].(map[string]any)["est_lines"] = 950
	putInbox(t, e.home, "bundle.json", d)
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	txt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "bundle.json.err.txt"))
	if err != nil || !strings.Contains(string(txt), "部分 2：估计行数 950") {
		t.Fatalf("rejection: %q %v", txt, err)
	}
	if n := e.count(`SELECT COUNT(*) FROM requirements`); n != 0 {
		t.Errorf("a rejected bundle stores nothing, got %d", n)
	}
}

// The program check of D-309 looks at every part's command items, and a
// missing program is reported under its part.
func TestInboxBundleProgramsChecked(t *testing.T) {
	e := newInboxEnv(t)
	e.s.d.ProgramProbe = func(_ context.Context, _ string, progs []string) ([]string, error) {
		var miss []string
		for _, p := range progs {
			if p == "pytest" {
				miss = append(miss, p)
			}
		}
		return miss, nil
	}
	d := bundleInboxDraft("R-p-1")
	a := d["parts"].([]any)[1].(map[string]any)["spec"].(map[string]any)["outcome"].([]any)[0].(map[string]any)
	a["verify"], a["verify_detail"] = "command", "pytest tests -k x"
	putInbox(t, e.home, "bundle.json", d)
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	txt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "bundle.json.err.txt"))
	if err != nil || !strings.Contains(string(txt), "E-ACC.cmd_missing") || !strings.Contains(string(txt), "部分 2：") {
		t.Fatalf("rejection: %q %v", txt, err)
	}
}

// The overlap advisory sees the modules of every part.
func TestDraftModulesOfBundle(t *testing.T) {
	raw, _ := json.Marshal(bundleInboxDraft("R-p-1"))
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(draftModules(d), ","); got != "api,calc" {
		t.Errorf("modules of a bundle = %q, want api,calc", got)
	}
}

// test:inbox-rejection-names-bundle (D-630): the .err.txt of an oversized draft
// offers a bundle; that of an oversized bundle part asks for more parts.
func TestInboxRejectionNamesBundle(t *testing.T) {
	t.Parallel()
	e := newInboxEnv(t)
	plain := inboxDraft("R-p-1", "m")
	plain["est_lines"] = 950
	bundle := bundleInboxDraft("R-p-2")
	bundle["parts"].([]any)[1].(map[string]any)["est_lines"] = 950
	putInbox(t, e.home, "plain.json", plain)
	putInbox(t, e.home, "bundle.json", bundle)
	for range 2 {
		if _, err := e.s.Inbox(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for file, want := range map[string]string{
		"plain.json":  "估计行数 950 > 800（拆分准则 f）：请拆成多个需求（或用 parts 打成一个包）后重新提交",
		"bundle.json": "部分 2：估计行数 950 > 800（拆分准则 f）：请把这个部分拆成同一个包里的更多部分后重新提交",
	} {
		txt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", file+".err.txt"))
		if err != nil || !strings.Contains(string(txt), want) {
			t.Errorf("%s: want %q in %q %v", file, want, txt, err)
		}
	}
}

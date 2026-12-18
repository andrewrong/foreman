package lifecycle

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `foreman draft check` runs CheckDraft: whatever the inbox rejects it rejects
// with the same lines.
func TestDraftCheckMatchesInbox(t *testing.T) {
	e := newInboxEnv(t)
	bad := inboxDraft("R-p-1", "m")
	bad["spec"].(map[string]any)["goal"] = strings.Repeat("g", 501)
	bad["spec"].(map[string]any)["outcome"].([]any)[0].(map[string]any)["ears"] = "the system is nice"
	raw, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	checked := e.s.CheckDraft(context.Background(), raw)
	putInbox(t, e.home, "bad.json", raw)
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	errTxt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "bad.json.err.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(checked) < 2 || strings.Join(checked, "\n")+"\n" != string(errTxt) {
		t.Errorf("draft check %q differs from the inbox's reasons %q", checked, errTxt)
	}
	if !strings.Contains(string(errTxt), "E-SPEC.goal.max_len") || !strings.Contains(string(errTxt), "E-ACC.ears.rule") {
		t.Errorf("sample did not trigger the expected codes: %q", errTxt)
	}
}

// hostPath is an absolute local path built at run time so this file itself
// stays clean of privguard hits.
func hostPath() string { return "/" + "Users" + "/someone/work/proj" }

func draftJSON(t *testing.T, mutate func(d map[string]any)) []byte {
	t.Helper()
	d := inboxDraft("R-p-1", "s")
	mutate(d)
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func wantPrivguardProblem(t *testing.T, problems []string, field string) {
	t.Helper()
	for _, p := range problems {
		if strings.Contains(p, field) && strings.Contains(p, "privguard") && strings.Contains(p, "abs-path") && strings.Contains(p, "P2") {
			if strings.Contains(p, hostPath()) {
				t.Errorf("problem repeats the matched text: %q", p)
			}
			return
		}
	}
	t.Errorf("no privguard problem naming %q and its rule in %q", field, problems)
}

func TestDraftCheckRejectsPrivguardHitInGoal(t *testing.T) {
	e := newInboxEnv(t)
	raw := draftJSON(t, func(d map[string]any) { d["spec"].(map[string]any)["goal"] = "Work in " + hostPath() + " now." })
	wantPrivguardProblem(t, e.s.CheckDraft(context.Background(), raw), "spec.goal")
}

func TestDraftCheckRejectsPrivguardHitInTitle(t *testing.T) {
	e := newInboxEnv(t)
	raw := draftJSON(t, func(d map[string]any) { d["spec"].(map[string]any)["title"] = "fix " + hostPath() })
	wantPrivguardProblem(t, e.s.CheckDraft(context.Background(), raw), "spec.title")
}

func TestDraftCheckRejectsPrivguardHitInSingleStepGoal(t *testing.T) {
	e := newInboxEnv(t)
	raw := draftJSON(t, func(d map[string]any) { d["single_step"].(map[string]any)["goal"] = "edit " + hostPath() })
	wantPrivguardProblem(t, e.s.CheckDraft(context.Background(), raw), "single_step.goal")
}

func TestDraftCheckPassesCleanTitleAndGoal(t *testing.T) {
	e := newInboxEnv(t)
	raw := draftJSON(t, func(d map[string]any) {})
	if p := e.s.CheckDraft(context.Background(), raw); len(p) != 0 {
		t.Errorf("clean draft rejected: %q", p)
	}
}

// The inbox rejects the same draft for the same reason, so a requirement whose
// goal privguard would later refuse in the commit never enters the pipeline.
func TestInboxRejectsPrivguardHitInGoal(t *testing.T) {
	e := newInboxEnv(t)
	raw := draftJSON(t, func(d map[string]any) { d["spec"].(map[string]any)["goal"] = "Work in " + hostPath() + " now." })
	putInbox(t, e.home, "bad.json", raw)
	if _, err := e.s.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	errTxt, err := os.ReadFile(filepath.Join(InboxDir(e.home), "rejected", "bad.json.err.txt"))
	if err != nil {
		t.Fatal(err)
	}
	wantPrivguardProblem(t, strings.Split(string(errTxt), "\n"), "spec.goal")
}

// test:draft-warnings-external-input (D-522)
func TestDraftWarningsExternalInput(t *testing.T) {
	mk := func(goal string, inputs string) []byte {
		return []byte(`{"schema_version":1,"req_id":"R-p-1","ready":true,"open_questions":[],"size":"m","single_step":null,
"kind":"behavior","layers":["compute"],"est_lines":100,` + inputs + `
"spec":{"title":"t","goal":"` + goal + `","current":[],"change":["c"],"outcome":[]}}`)
	}
	has := func(ws []string) bool {
		for _, w := range ws {
			if strings.Contains(w, "inputs") {
				return true
			}
		}
		return false
	}
	if !has(DraftWarnings(mk("Parse the output of the usage tool", ""), Wiring{})) {
		t.Error("no warning for an external parse without inputs")
	}
	if !has(DraftWarnings(mk("解析第三方接口返回的额度", ""), Wiring{})) {
		t.Error("no warning for the Chinese phrasing")
	}
	with := `"inputs":[{"name":"u","kind":"cli","source":"x","sample":"{}"}],`
	if has(DraftWarnings(mk("Parse the output of the usage tool", with), Wiring{})) {
		t.Error("warned although inputs are attached")
	}
	if has(DraftWarnings(mk("Show a new column on the summary page", ""), Wiring{})) {
		t.Error("warned for a plain draft")
	}
}

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// TestDraftCheckRefusesTextPrivguardWouldRefuseLater drives the composed
// daemon's draft check (the code behind `foreman draft check`, the inbox and
// submit) with a draft whose goal holds a local absolute path and one whose
// title holds an owner term from the project's terms list: both are rejected
// naming the field and the rule, without repeating the text (D-459).
func TestDraftCheckRefusesTextPrivguardWouldRefuseLater(t *testing.T) {
	t.Parallel()
	cfg, _ := PipelineConfig(t, NewScriptQueue(t), nil)
	termsPath := app.ProjectTermsPath(cfg.Home, "p")
	if err := os.MkdirAll(filepath.Dir(termsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	term := "zork" + "wizard"
	if err := os.WriteFile(termsPath, []byte(term+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	draft := func(title, goal string) []byte {
		raw, err := json.Marshal(map[string]any{"schema_version": 1, "req_id": "R-p-9", "size": "s", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 50,
			"spec": map[string]any{"title": title, "goal": goal, "current": []any{}, "change": []any{"sum.go"},
				"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Sum(1, 2) 时，系统应当返回 3", "verify": "test", "verify_detail": "go test ./... runs TestSum", "sandbox_ok": true}}},
			"single_step": map[string]any{"goal": "add Sum", "acceptance": []any{"A1"}, "touches": []any{"sum.go"}}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	hostDir := "/" + "Users" + "/someone/work/proj"
	for _, c := range []struct{ name, title, goal, field, text string }{
		{"path in goal", "add Sum", "Work in " + hostDir, "spec.goal", hostDir},
		{"term in title", "add " + term + " Sum", "Sum adds two ints", "spec.title", term},
	} {
		got := strings.Join(a.Sched.Drafts().CheckDraft(context.Background(), draft(c.title, c.goal)), "\n")
		if !strings.Contains(got, c.field+": E-SPEC.input.private: privguard") || strings.Contains(got, c.text) {
			t.Errorf("%s: problems %q do not name %s and privguard, or repeat the text", c.name, got, c.field)
		}
	}
	if got := a.Sched.Drafts().CheckDraft(context.Background(), draft("add Sum", "Sum adds two ints")); strings.Contains(strings.Join(got, "\n"), "privguard") {
		t.Errorf("clean text rejected: %q", got)
	}
}

// TestDraftCheckAppliesCurrentPrivguardRules drives the same entry point with
// what privguard v1.1.0 changed (D-685): a card number is refused, and a number
// of the phone shape that is the whole value of an amount field passes. The
// values are invented and put together here.
func TestDraftCheckAppliesCurrentPrivguardRules(t *testing.T) {
	t.Parallel()
	cfg, _ := PipelineConfig(t, NewScriptQueue(t), nil)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	check := func(goal string) string {
		raw, err := json.Marshal(map[string]any{"schema_version": 1, "req_id": "R-p-9", "size": "s", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 50,
			"spec": map[string]any{"title": "add Sum", "goal": goal, "current": []any{}, "change": []any{"sum.go"},
				"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Sum(1, 2) 时，系统应当返回 3", "verify": "test", "verify_detail": "go test ./... runs TestSum", "sandbox_ok": true}}},
			"single_step": map[string]any{"goal": "add Sum", "acceptance": []any{"A1"}, "touches": []any{"sum.go"}}})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(a.Sched.Drafts().CheckDraft(context.Background(), raw), "\n")
	}
	card := "41111111" + "11111103" // Luhn-valid, not a published test number
	if got := check("Refund " + card); !strings.Contains(got, "spec.goal: E-SPEC.input.private: privguard") || !strings.Contains(got, "card-number") || strings.Contains(got, card) {
		t.Errorf("card number: problems %q", got)
	}
	amount := `{"revenue": ` + "139" + "00000000" + `}`
	if got := check(amount); strings.Contains(got, "privguard") {
		t.Errorf("amount field rejected: %q", got)
	}
}

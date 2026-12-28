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
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:inbox-refuses-private-data-wired (D-649): the composed daemon refuses a
// draft whose sample carries private data and repeats none of it.
func TestInboxRefusesPrivateDataWired(t *testing.T) {
	t.Parallel()
	cfg, _ := PipelineConfig(t, NewScriptQueue(t), nil)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	mail := "alice" + "@" + "corp-mail.io" // assembled at run time (privguard P2)
	raw, err := json.Marshal(map[string]any{"schema_version": 1, "req_id": "R-p-9", "size": "s", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 50,
		"inputs": []any{map[string]any{"name": "out", "kind": "cli", "source": "tool status", "sample": "owner " + mail}},
		"spec": map[string]any{"title": "add Sum", "goal": "Sum adds two ints", "current": []any{}, "change": []any{"sum.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Sum(1, 2) 时，系统应当返回 3", "verify": "test", "verify_detail": "go test ./... runs TestSum", "sandbox_ok": true}}},
		"single_step": map[string]any{"goal": "add Sum", "acceptance": []any{"A1"}, "touches": []any{"sum.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	inbox := filepath.Join(cfg.Home, "inbox")
	testkit.WriteFile(t, filepath.Join(inbox, "R-p-9.json"), string(raw))
	if _, err := a.Sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	why, err := os.ReadFile(filepath.Join(inbox, "rejected", "R-p-9.json.err.txt"))
	if err != nil || !strings.Contains(string(why), "inputs[0].sample: E-SPEC.input.private") || strings.Contains(string(why), mail) || !strings.Contains(string(why), "inputs[0].sample: E-SPEC.input.fake") { // D-666: wired judge
		t.Fatalf("reasons = %q, %v; want the field named and the value absent", why, err)
	}
}

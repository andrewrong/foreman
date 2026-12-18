package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/draft"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:inbox-moves-staged-attachments-wired (D-526): through the composed
// daemon, a draft delivered with staged design files is accepted by the inbox
// and the files end up under attach/<req_id>, the place the sessions read; the
// stage in the inbox is gone.
func TestInboxMovesStagedAttachmentsWired(t *testing.T) {
	t.Parallel()
	cfg, _ := PipelineConfig(t, NewScriptQueue(t), nil)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	raw, err := json.Marshal(map[string]any{"schema_version": 1, "req_id": "R-p-9", "size": "s", "ready": true, "kind": "behavior", "layers": []string{"compute"}, "est_lines": 50,
		"design": []any{map[string]any{"path": "design/home.png", "note": "home page"}},
		"spec": map[string]any{"title": "add Sum", "goal": "Sum adds two ints", "current": []any{}, "change": []any{"sum.go"},
			"outcome": []any{map[string]any{"id": "A1", "ears": "当调用 Sum(1, 2) 时，系统应当返回 3", "verify": "test", "verify_detail": "go test ./... runs TestSum", "sandbox_ok": true}}},
		"single_step": map[string]any{"goal": "add Sum", "acceptance": []any{"A1"}, "touches": []any{"sum.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	png := "\x89PNG\r\n\x1a\nbytes"
	if _, err := draft.DeliverWithFiles(cfg.Home, "R-p-9", raw, map[string][]byte{"home.png": []byte(png)}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sched.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(draft.AttachRoot(cfg.Home), "R-p-9", "home.png"))
	if err != nil || string(got) != png {
		t.Fatalf("attached file = %q, %v; want the staged bytes", got, err)
	}
	if _, err := os.Stat(draft.StageDir(cfg.Home, "R-p-9")); !os.IsNotExist(err) {
		t.Errorf("stage dir still in the inbox: %v", err)
	}
}

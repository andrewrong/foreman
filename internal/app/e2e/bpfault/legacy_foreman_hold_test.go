package bpfault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:legacy-foreman-hold-loads (D-676): a row and an issue-log line left by
// the removed hold=foreman still load: the daemon ticks, another requirement
// merges and `foreman status` has no section for the old hold.
func TestLegacyForemanHoldLoads(t *testing.T) {
	t.Parallel()
	_, a, clk, cfg := WorldTuned(t, NewScriptQueue(t), func(c *app.Config) { c.ScriptFor = nil })
	SeedReq(t, a, clk, "R-old")
	SqlExec(t, a, `UPDATE requirements SET hold = 'foreman', foreman_defect = '{"reason":"old defect","evidence":"x","count":1}' WHERE id = 'R-old'`)
	issues := filepath.Join(cfg.Home, "db", "issues.jsonl")
	if err := os.WriteFile(issues, []byte(`{"time":"2026-11-30T09:00:00Z","project":"p","where":"R-old","class":"foreman","command":"R-old#1"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "done")
	if _, err := a.Sched.Tick(context.Background()); err != nil {
		t.Fatalf("tick over the old row: %v", err)
	}
	var hold string
	Query(t, a, `SELECT hold FROM requirements WHERE id = 'R-old'`, &hold)
	if hold != "foreman" {
		t.Errorf("old row's hold = %q, want it left as it was", hold)
	}
	if got := strings.Join(a.IssueLines(), "\n"); strings.Contains(got, "old defect") {
		t.Errorf("foreman status still lists the removed hold:\n%s", got)
	}
}

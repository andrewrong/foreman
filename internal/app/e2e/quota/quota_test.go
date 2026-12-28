package quota

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// TestQuotaStatusSurvivesRestart (D-515): a coder session that reports both
// quota windows through its stream reaches the status quota of the composed
// daemon (both windows, reset times, the gate's pause line), and a daemon
// started again on the same home still shows it, marked stale once it is old.
func TestQuotaStatusSurvivesRestart(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	reset5, reset7 := clk.Now().Add(2*time.Hour), clk.Now().Add(80*time.Hour)
	var sc scripted.Script
	raw, err := os.ReadFile(f.Scripts[api.RoleCoder])
	if err != nil || json.Unmarshal(raw, &sc) != nil {
		t.Fatalf("coder script: %v", err)
	}
	sc.Actions = append([]scripted.Action{{RateLimit: map[string]meter.ClaudeWindow{
		"five_hour": {Utilization: 0.29, ResetsAt: reset5.Unix(), Status: "allowed"},
		"seven_day": {Utilization: 0.15, ResetsAt: reset7.Unix(), Status: "allowed"},
	}}}, sc.Actions...)
	raw, _ = json.Marshal(sc)
	if err := os.WriteFile(f.Scripts[api.RoleCoder], raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "done")

	q := a.ResourceStatus(context.Background()).Quota
	if q == nil || q.PausePct != 90 || len(q.Windows) != 2 {
		t.Fatalf("quota = %+v, want pause line 90 and two windows", q)
	}
	w5, w7 := q.Windows[0], q.Windows[1]
	if w5.Window != "5h" || w5.UsedPct != 29 || w5.ResetsAt.Unix() != reset5.Unix() || w5.Stale {
		t.Errorf("5h = %+v", w5)
	}
	if w7.Window != "7d" || w7.UsedPct != 15 || w7.ResetsAt.Unix() != reset7.Unix() {
		t.Errorf("7d = %+v", w7)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	clk.Advance(time.Hour)
	b, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	q = b.ResourceStatus(context.Background()).Quota
	if q == nil || len(q.Windows) != 2 || q.Windows[0].UsedPct != 29 || q.Windows[1].UsedPct != 15 {
		t.Fatalf("after restart: %+v", q)
	}
	if !q.Windows[0].Stale || !q.Windows[1].Stale {
		t.Errorf("readings an hour old must be stale: %+v", q.Windows)
	}
}

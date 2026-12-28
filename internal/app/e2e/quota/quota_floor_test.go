package quota

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// TestModelQuotaFloorConfigReachesGate: runtime.toml
// resources.model_quota_floor_percent=5 makes the composed daemon's dispatch
// gate pause the model quota only at 95% used, and its status report that
// pause line.
func TestModelQuotaFloorConfigReachesGate(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ModelQuotaFloorPct = 5
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })

	if q := a.ResourceStatus(context.Background()).Quota; q == nil || q.PausePct != 95 {
		t.Fatalf("quota = %+v, want pause line 95", q)
	}
	acquire := func(used float64) gate.Decision {
		a.Meters.IngestClaude("max-1", meter.ClaudeRateLimitInfo{UnifiedWindows: map[string]meter.ClaudeWindow{
			"seven_day": {Utilization: used}}}, clk.Now())
		d, err := a.Gate.Acquire(context.Background(), gate.Demand{Priority: gate.P0,
			Items: []gate.Item{{Resource: "model/claude/max-1/7d", Amount: 1}}, Caller: gate.Caller{Project: "p", Stage: "code"}})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if !acquire(0.91).Allowed() {
		t.Error("refused at 91% used, want allowed")
	}
	if acquire(0.96).Allowed() {
		t.Error("allowed at 96% used, want paused")
	}
}

package e2e_test

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/testkit"
)

// record notes, by run id, what each session was started with ("model/effort"),
// read from the init line a scripted session prints.
func record(t *testing.T, home string, seen map[string]string) {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(home, "*", "*", "stdout.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range logs {
		first, _, ok := strings.Cut(testkit.ReadFile(t, p), "\n")
		var init struct{ Model, Effort string }
		if ok && json.Unmarshal([]byte(first), &init) == nil {
			seen[filepath.Base(filepath.Dir(p))] = init.Model + "/" + init.Effort
		}
	}
}

// The tier decides the model, effort and cost cap the sessions of a
// requirement are started with (D-651).
func TestModelTierLaunches(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		mode     string
		estLines int
		repair   bool
		want     []string // coder and reviewer sessions in launch order
		cap      string
		tiers    string
	}{
		"normal":          {"normal", 450, false, []string{"sonnet/", "opus/"}, "15.0", "normal,normal"},
		"high large":      {"high", 450, false, []string{"opus/", "opus/medium"}, "30.0", "high,high"},
		"high small":      {"high", 100, false, []string{"sonnet/", "opus/medium"}, "5.0", "high,high"},
		"high repair":     {"high", 100, true, []string{"sonnet/", "opus/medium", "opus/", "opus/medium"}, "10.0", "high,high,high,high"},
		"never set, idle": {"", 450, false, []string{"sonnet/", "opus/"}, "15.0", "normal,normal"},
		"never set, rich": {"", 450, false, []string{"opus/", "opus/medium"}, "30.0", "high,high"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := NewScriptQueue(t)
			q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
			if c.repair {
				q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3))
				q.Push(api.RoleCoder, CoderCommits("document Sum", map[string]string{"sum.md": "Sum\n"}))
			}
			q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
			_, a, clk, cfg := WorldModels(t, q, 50, map[string]string{"coder": "sonnet", "reviewer": "opus"})
			if name == "never set, rich" {
				for window, left := range map[string]time.Duration{"5h": 2 * time.Hour, "7d": 72 * time.Hour} {
					a.Meters.ObserveModel(meter.ModelWindow{Harness: "claude", Window: window, UsedPct: 10, ResetsAt: clk.Now().Add(left), MeasuredAt: clk.Now()})
				}
			}
			if c.mode != "" {
				if _, err := meter.TierCommand(a.Stores.Work, clk.Now, a.Meters.ModelWindows)(context.Background(), c.mode); err != nil {
					t.Fatal(err)
				}
			}
			InsertBlueprintReq(t, a)
			SqlExec(t, a, `UPDATE requirements SET spec = json_set(spec, '$.sizing', json_object('est_lines', ?))`, c.estLines)
			seen := map[string]string{}
			DriveBlueprint(t, a, clk, 200, "done", func() { record(t, cfg.Home, seen) })
			var got []string
			for _, run := range slices.Sorted(maps.Keys(seen)) { // run ids ascend in launch order
				got = append(got, seen[run])
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("launched %v, want %v", got, c.want)
			}
			var tiers, cost string
			Query(t, a, `SELECT COALESCE(group_concat(tier), '') FROM (SELECT tier FROM runs WHERE role IN ('coder', 'reviewer') ORDER BY started_at, id)`, &tiers)
			Query(t, a, `SELECT printf('%.1f', json_extract(bp, '$.cost_cap')) FROM requirements WHERE id = 'R-m1'`, &cost)
			if tiers != c.tiers || cost != c.cap {
				t.Errorf("tiers %s cap %s, want %s and %s", tiers, cost, c.tiers, c.cap)
			}
		})
	}
}

package quota_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/cli/opscmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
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

// `foreman tier` switches through the daemon's socket, without a restart of the
// daemon, and `foreman status` says which tier is in effect and why (D-651).
func TestModelTierCommandAndStatus(t *testing.T) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	home := testkit.ShortDir(t, "fmt")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_HOME", home)
	sock := server.SocketPath(home)
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	// serve starts the daemon's API over a freshly composed app; the returned
	// func stops both, as a daemon restart does.
	serve := func() func() {
		a, err := app.Compose(context.Background(), f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {}))
		if err != nil {
			t.Fatal(err)
		}
		ln, err := server.Listen(home)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		src := server.Source{Work: a.Stores.Work, Clock: clk, Home: home, Alive: stages.ProcAlive,
			Quota: a.QuotaHook(clk, nil), Tier: meter.TierCommand(a.Stores.Work, clk.Now, a.Meters.ModelWindows)}
		go func() { done <- server.Serve(ctx, ln, src.Handler()) }()
		return func() {
			cancel()
			if err := errors.Join(<-done, a.Close()); err != nil {
				t.Error(err)
			}
		}
	}
	run := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := opscmd.Tier(args, &out, &errOut)
		return code, out.String() + errOut.String()
	}
	status := func() string {
		var out bytes.Buffer
		if err := client.Status(context.Background(), home, clk, time.UTC, stages.ProcAlive, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	wantBoth := func(line string) {
		t.Helper()
		if code, out := run(); code != 0 || !strings.Contains(out, line) {
			t.Errorf("foreman tier: %d %q, want %q", code, out, line)
		}
		if out := status(); !strings.Contains(out, line) {
			t.Errorf("foreman status lacks %q:\n%s", line, out)
		}
	}
	stop := serve()
	wantBoth("模型档位：自动（当前普通；原因：5h 额度读数缺失或过期；7d 额度读数缺失或过期）")
	if err := client.Quota(context.Background(), sock, server.QuotaCommand{Harness: "claude", Windows: []server.QuotaReading{
		{Window: "5h", UsedPct: 10, ResetsAt: clk.Now().Add(2 * time.Hour).Unix()},
		{Window: "7d", UsedPct: 20, ResetsAt: clk.Now().Add(72 * time.Hour).Unix()}}}); err != nil {
		t.Fatal(err)
	}
	wantBoth("模型档位：自动（当前高配；原因：5h 剩余 90%，距重置还有 2h00m；7d 剩余 80%，距重置还有 3d0h）")
	if code, out := run("normal"); code != 0 || !strings.Contains(out, "模型档位：普通（手动设定）") {
		t.Errorf("foreman tier normal: %d %q", code, out)
	}
	wantBoth("模型档位：普通（手动设定）")
	stop()
	stop = serve()
	defer stop()
	wantBoth("模型档位：普通（手动设定）")
	for _, args := range [][]string{{"turbo"}, {"high", "normal"}} {
		if code, out := run(args...); code == 0 || !strings.Contains(out, "auto|high|normal") {
			t.Errorf("foreman tier %v: %d %q, want a refusal naming the choices", args, code, out)
		}
	}
	wantBoth("模型档位：普通（手动设定）")
}

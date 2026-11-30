package history

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

type watchRig struct {
	t      *testing.T
	h      *History
	clk    *clock.Fake
	w      *Watcher
	notice []string
	quiet  bool
}

func newWatchRig(t *testing.T) *watchRig {
	t.Helper()
	h, clk := open(t)
	r := &watchRig{t: t, h: h, clk: clk}
	r.w = &Watcher{Hist: h, Meters: meter.NewStore(), Config: meter.DefaultConfig(), Clock: clk, Loc: time.UTC,
		Send:  func(_ context.Context, text string) error { r.notice = append(r.notice, text); return nil },
		Quiet: func(time.Time) bool { return r.quiet }}
	return r
}

func (r *watchRig) tick() int {
	r.t.Helper()
	before := len(r.notice)
	if err := r.w.Tick(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	return len(r.notice) - before
}

func (r *watchRig) rec(at time.Time, resource string, n int64) {
	r.t.Helper()
	if err := r.h.Record(context.Background(), at, resource, "code", "p", n, 0); err != nil {
		r.t.Fatal(err)
	}
}

// seedHourly gives every hour of the 7 days before the current one the same
// consumption.
func (r *watchRig) seedHourly(resource string, perHour int64) {
	cur := r.clk.Now().Truncate(time.Hour)
	for i := 1; i <= 7*24; i++ {
		r.rec(cur.Add(-time.Duration(i)*time.Hour), resource, perHour)
	}
}

// D-120 3: an hour of GitHub REST calls above 5x the project's 7-day hourly
// median (and at least 300), or a day of model cost above 3x the daily median
// (and at least $5), tells the owner once per 6 hours.
func TestAbnormalUsageAlertsOwner(t *testing.T) {
	t.Run("github rest burst", abnormalGithubBurst)
	t.Run("github rest below the absolute minimum", abnormalGithubUnderMinimum)
	t.Run("model cost", abnormalModelCost)
	t.Run("quiet window holds the notice back", abnormalQuietWindow)
}

func abnormalGithubBurst(t *testing.T) {
	r := newWatchRig(t)
	r.seedHourly(ResGitHubREST, 40)
	if n := r.tick(); n != 0 {
		t.Fatalf("normal history sent %d notices", n)
	}
	r.rec(r.clk.Now(), ResGitHubREST, 400)
	r.clk.Advance(time.Minute)
	if n := r.tick(); n != 1 {
		t.Fatalf("burst sent %d notices, want 1", n)
	}
	if got := r.notice[0]; !strings.Contains(got, "GitHub REST") || !strings.Contains(got, "p 最近一小时 432 次") || !strings.Contains(got, "中位数 40") {
		t.Errorf("notice %q", got)
	}
	r.clk.Advance(20 * time.Minute)
	r.rec(r.clk.Now(), ResGitHubREST, 400)
	if n := r.tick(); n != 0 {
		t.Errorf("same alert again within 6h sent %d notices", n)
	}
	if got := r.w.Alerts(); len(got) != 1 || !strings.Contains(got[0], "GitHub REST") {
		t.Errorf("status alerts %q, want the condition while it holds", got)
	}
	r.clk.Advance(6 * time.Hour)
	r.rec(r.clk.Now(), ResGitHubREST, 400)
	if n := r.tick(); n != 1 {
		t.Errorf("after 6h sent %d notices, want 1 more", n)
	}
}

func abnormalGithubUnderMinimum(t *testing.T) {
	r := newWatchRig(t)
	r.seedHourly(ResGitHubREST, 10)
	r.rec(r.clk.Now(), ResGitHubREST, 250) // 25x the median, but under 300 calls
	if n := r.tick(); n != 0 || len(r.w.Alerts()) != 0 {
		t.Errorf("under 300 calls: %d notices, alerts %q", n, r.w.Alerts())
	}
}

func abnormalModelCost(t *testing.T) {
	r := newWatchRig(t)
	day := r.clk.Now().Truncate(24 * time.Hour)
	for i := 1; i <= 7; i++ {
		r.rec(day.AddDate(0, 0, -i).Add(12*time.Hour), ResModelCost, 2_000_000) // $2 a day
	}
	r.rec(day, ResModelCost, 4_500_000) // 2.25x the median and under $5
	if n := r.tick(); n != 0 {
		t.Fatalf("$4.50 against a $2 median sent %d notices", n)
	}
	r.rec(day, ResModelCost, 2_500_000) // $7.00 today
	r.clk.Advance(time.Minute)
	if n := r.tick(); n != 1 {
		t.Fatalf("$7.00 against a $2 median sent %d notices, want 1", n)
	}
	if got := r.notice[0]; !strings.Contains(got, "模型费用异常") || !strings.Contains(got, "$7.00") || !strings.Contains(got, "$2.00") {
		t.Errorf("notice %q", got)
	}
	r.clk.Advance(time.Minute)
	if n := r.tick(); n != 0 {
		t.Errorf("same alert again within 6h sent %d notices", n)
	}
}

func abnormalQuietWindow(t *testing.T) {
	r := newWatchRig(t)
	r.seedHourly(ResGitHubREST, 40)
	r.rec(r.clk.Now(), ResGitHubREST, 400)
	r.quiet = true
	if n := r.tick(); n != 0 {
		t.Fatalf("sent %d notices in the quiet window", n)
	}
	r.quiet = false
	r.clk.Advance(2 * time.Minute)
	if n := r.tick(); n != 1 {
		t.Errorf("sent %d notices after the window, want the held one", n)
	}
}

// D-120 3: below warn tells the owner once per 6 hours per resource; below
// floor or exhausted tells at once, once per occurrence, also in the quiet
// window.
func TestResourceLevelAlerts(t *testing.T) {
	r := newWatchRig(t)
	set := func(left int64) {
		r.w.Meters.Observe(meter.Reading{Resource: ResGitHubREST, Capacity: 5000, Used: 5000 - left,
			ResetsAt: r.clk.Now().Add(30 * time.Minute), MeasuredAt: r.clk.Now()})
	}
	set(800) // below warn (20%), above floor (10%)
	r.quiet = true
	if n := r.tick(); n != 0 {
		t.Fatalf("warn sent %d notices in the quiet window", n)
	}
	r.quiet = false
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[0], "资源不足：github/rest 剩余 800/5000") {
		t.Fatalf("warn: %d notices %q", len(r.notice), r.notice)
	}
	if n := r.tick(); n != 0 {
		t.Errorf("warn repeated at once: %d", n)
	}
	r.clk.Advance(6 * time.Hour)
	set(800)
	if n := r.tick(); n != 1 {
		t.Errorf("warn after 6h: %d notices, want 1", n)
	}

	r.quiet = true
	set(300) // below floor
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[len(r.notice)-1], "资源低于下限") {
		t.Fatalf("floor in the quiet window: %q", r.notice)
	}
	if n := r.tick(); n != 0 {
		t.Errorf("floor repeated in one occurrence: %d", n)
	}
	set(4000) // recovered
	r.tick()
	set(300) // a new occurrence
	if n := r.tick(); n != 1 {
		t.Errorf("new floor occurrence sent %d notices, want 1", n)
	}

	set(4000)
	r.w.Meters.MarkExhausted(ResGitHubGraphQL, r.clk.Now().Add(time.Hour))
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[len(r.notice)-1], "资源耗尽：github/graphql") {
		t.Fatalf("exhausted: %q", r.notice)
	}
	if n := r.tick(); n != 0 {
		t.Errorf("exhausted repeated in one occurrence: %d", n)
	}
}

// D-120 1: the usage rows carry the model tokens and cost per project and the
// last hour counts the current bucket plus the part of the previous one that is
// still inside the hour.
func TestLastHourProratesPreviousBucket(t *testing.T) {
	r := newWatchRig(t)
	cur := r.clk.Now().Truncate(time.Hour) // the clock is 10 minutes into it
	r.rec(cur.Add(-time.Hour), ResGitHubREST, 600)
	r.rec(cur, ResGitHubREST, 50)
	got, err := r.h.LastHour(context.Background(), ResGitHubREST, r.clk.Now())
	if err != nil || got != 50+500 {
		t.Errorf("LastHour = %d, %v; want 550", got, err)
	}
	if err := r.h.RecordModel(context.Background(), r.clk.Now(), "p", "coder", 1200, 0.5); err != nil {
		t.Fatal(err)
	}
	rows, _ := r.h.Query(context.Background(), ResModelCost, cur, cur.Add(time.Hour))
	if len(rows) != 1 || rows[0].Consumed != 500_000 || rows[0].Project != "p" || rows[0].CallerStage != "coder" {
		t.Errorf("cost row %+v", rows)
	}
}

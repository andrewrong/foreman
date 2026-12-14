package failure

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type stallRig struct {
	t       *testing.T
	st      *sqlite.Stores
	clk     *clock.Fake
	mainTxt []string
	left    map[string][]string // project -> texts left in mailboxes
	windows map[string][]string // project -> window ids
	running map[string]bool
	owner   []string
	retried []string
	judge   fakeJudge
	bad     map[string]string
	woken   []string          // windows woken
	wakeErr error             // makes the wake fail
	noted   map[string]string // window id -> note left by id
	s       Stalls
}

type fakeJudge struct{ unrelated, advanced bool }

func (j fakeJudge) Unrelated(context.Context, string) (bool, error)    { return j.unrelated, nil }
func (j fakeJudge) MainAdvanced(context.Context, string) (bool, error) { return j.advanced, nil }

func newStallRig(t *testing.T) *stallRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &stallRig{t: t, st: st, clk: clk, left: map[string][]string{}, windows: map[string][]string{"demo": {"demo"}},
		running: map[string]bool{}, bad: map[string]string{}, noted: map[string]string{}}
	r.s = Stalls{Work: st.Work, Global: st.Global, Clock: clk, After: time.Hour, Remind: 12 * time.Hour, AutoRetry: true,
		Main:      func(_ context.Context, text string) error { r.mainTxt = append(r.mainTxt, text); return nil },
		Leave:     func(p, text string) ([]string, error) { r.left[p] = append(r.left[p], text); return r.windows[p], nil },
		Running:   func(id string) (bool, error) { return r.running[id], nil },
		Wake:      func(id string) error { r.woken = append(r.woken, id); return r.wakeErr },
		Note:      func(id, text string) error { r.noted[id] += text; return nil },
		Owner:     func(_ context.Context, text string) error { r.owner = append(r.owner, text); return nil },
		Retry:     func(_ context.Context, req, ask string) error { r.retried = append(r.retried, req+"/"+ask); return nil },
		Judge:     &r.judge,
		Unchecked: func(context.Context) map[string]string { return r.bad },
	}
	return r
}

func (r *stallRig) exec(q string, args ...any) {
	r.t.Helper()
	err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		r.t.Fatalf("exec %q: %v", q, err)
	}
}

func (r *stallRig) req(id, bp, after string) {
	r.t.Helper()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS}
	if err := state.InsertRequirement(context.Background(), r.st.Work, req); err != nil { // the sanctioned writer (C-01)
		r.t.Fatal(err)
	}
	r.exec(`UPDATE requirements SET bp = ?, after = ? WHERE id = ?`, bp, after, id)
}

func (r *stallRig) ask(id, req, what, checked string) {
	r.t.Helper()
	sent := r.clk.Now().UTC().Format(time.RFC3339Nano)
	r.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
		VALUES (?, ?, 'H5', ?, ?, 'c', ?, '[{"id":"retry"},{"id":"drop"}]', 'retry', 'open', ?, ?)`, id, req, req, what, checked, sent, sent)
}

const handedOff = `{"state":"handed_off","handoff_from":"ci_wait","handoff_head":"abc","signatures":["sigA"]}`

func TestStallRoutesToTheResponsibleWindow(t *testing.T) {
	r := newStallRig(t)
	r.running["demo"] = true
	r.req("R-demo-1", handedOff, "[]")
	r.req("R-demo-2", `{"state":"queued"}`, `["R-demo-1"]`)
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：CI 失败", "蓝图状态机 hold_ci")
	r.s.AutoRetry = false
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())

	if got := r.left["demo"]; len(got) != 1 || !strings.Contains(got[0], "R-demo-1") || !strings.Contains(got[0], "sigA") ||
		!strings.Contains(got[0], "需求窗口") || !strings.Contains(got[0], "R-demo-2") {
		t.Fatalf("project window note = %q", got)
	}
	if len(r.mainTxt) != 0 || len(r.owner) != 0 {
		t.Fatalf("a running window needs no main note or owner notice: %q %q", r.mainTxt, r.owner)
	}
}

func TestStallFoundBeforeThresholdIsNotTold(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", handedOff, "[]")
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：x", "蓝图状态机 hold_ci")
	r.s.AutoRetry = false
	r.clk.Advance(30 * time.Minute)
	r.s.Tick(context.Background())
	if len(r.left["demo"])+len(r.mainTxt)+len(r.owner) != 0 {
		t.Fatalf("told before stall_after: %v %v %v", r.left, r.mainTxt, r.owner)
	}
}

func TestStallForemanFaultGoesToMainWindow(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", `{"state":"handed_off","fault":"x","signatures":["s"]}`, "[]")
	r.ask("Q-demo-1", "R-demo-1", "foreman 自身故障：keeper 丢了", "蓝图状态机 hold_review")
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.mainTxt) != 1 || !strings.Contains(r.mainTxt[0], "keeper 丢了") || !strings.Contains(r.mainTxt[0], "主窗口") {
		t.Fatalf("main note = %q", r.mainTxt)
	}
	if len(r.left["demo"]) != 0 {
		t.Fatalf("fault must not go to the project window: %q", r.left)
	}
}

func TestStallOwnerDecisionIsNotRerouted(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", `{"state":"holding"}`, "[]")
	r.ask("Q-demo-1", "R-demo-1", "预算超了，要不要继续", "蓝图状态机 hold_cost")
	r.clk.Advance(48 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.left["demo"])+len(r.mainTxt)+len(r.owner) != 0 {
		t.Fatalf("owner decision rerouted: %v %v %v", r.left, r.mainTxt, r.owner)
	}
}

func TestStallWindowNotRunningNamesItToTheOwner(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", handedOff, "[]")
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：x", "蓝图状态机 hold_ci")
	r.s.AutoRetry = false
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.left["demo"]) != 1 {
		t.Fatalf("the mailbox note is still left: %q", r.left)
	}
	if len(r.owner) != 1 || !strings.Contains(r.owner[0], "demo") || !strings.Contains(r.owner[0], "foreman window demo") {
		t.Fatalf("owner notice = %q", r.owner)
	}
}

func TestStallWithoutAWindowTellsMainAndOwner(t *testing.T) {
	r := newStallRig(t)
	r.windows = map[string][]string{}
	r.req("R-demo-1", handedOff, "[]")
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：x", "蓝图状态机 hold_ci")
	r.s.AutoRetry = false
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.mainTxt) != 1 || len(r.owner) != 1 || !strings.Contains(r.owner[0], "foreman window add") {
		t.Fatalf("main %q owner %q", r.mainTxt, r.owner)
	}
}

func TestStallToldOnceThenRemindedOnce(t *testing.T) {
	r := newStallRig(t)
	r.running["demo"] = true
	r.req("R-demo-1", handedOff, "[]")
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：x", "蓝图状态机 hold_ci")
	r.s.AutoRetry = false
	ctx := context.Background()
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(ctx)
	r.clk.Advance(time.Hour)
	r.s.Tick(ctx)
	if len(r.left["demo"]) != 1 {
		t.Fatalf("told twice under the same stall: %q", r.left)
	}
	r.clk.Advance(12 * time.Hour)
	r.s.Tick(ctx)
	r.clk.Advance(24 * time.Hour)
	r.s.Tick(ctx)
	got := r.left["demo"]
	if len(got) != 2 || !strings.HasPrefix(got[1], "【提醒") {
		t.Fatalf("want one reminder, got %q", got)
	}
	// A new signature is a new stall and is told again.
	r.exec(`UPDATE requirements SET bp = json_set(bp, '$.signatures', json('["sigA","sigB"]')) WHERE id = 'R-demo-1'`)
	r.s.Tick(ctx)
	if len(r.left["demo"]) != 3 || !strings.Contains(r.left["demo"][2], "sigB") {
		t.Fatalf("new signature not told: %q", r.left)
	}
}

func TestStallMergedButNotLiveGoesToMain(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", `{"state":"done"}`, "[]")
	r.exec(`INSERT INTO req_live (req_id, project, merged_at, state) VALUES ('R-demo-1', 'demo', ?, 'pending')`,
		r.clk.Now().UTC().Format(time.RFC3339Nano))
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.mainTxt) != 1 || !strings.Contains(r.mainTxt[0], "R-demo-1") || !strings.Contains(r.mainTxt[0], "部署") {
		t.Fatalf("main note = %q", r.mainTxt)
	}
}

func TestStallUncheckedProjectListsWaitingRequirements(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", `{"state":"queued"}`, "[]")
	r.bad["demo"] = "go build failed"
	ctx := context.Background()
	r.s.Tick(ctx) // first seen now
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(ctx)
	if len(r.mainTxt) != 1 || !strings.Contains(r.mainTxt[0], "go build failed") || !strings.Contains(r.mainTxt[0], "R-demo-1") {
		t.Fatalf("main note = %q", r.mainTxt)
	}
	delete(r.bad, "demo") // passes again: forgotten, a later failure is a new stall
	r.s.Tick(ctx)
	r.bad["demo"] = "again"
	r.s.Tick(ctx)
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(ctx)
	if len(r.mainTxt) != 2 {
		t.Fatalf("a new failure of the check is told again: %q", r.mainTxt)
	}
}

func TestStallAutoRetryOncePerSignature(t *testing.T) {
	r := newStallRig(t)
	r.running["demo"] = true
	r.judge = fakeJudge{unrelated: true, advanced: true}
	r.req("R-demo-1", handedOff, "[]")
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：CI 失败", "蓝图状态机 hold_ci")
	ctx := context.Background()
	r.s.Tick(ctx) // immediately, no threshold wait
	if len(r.retried) != 1 || r.retried[0] != "R-demo-1/Q-demo-1" {
		t.Fatalf("retried = %q", r.retried)
	}
	if len(r.left["demo"]) != 0 {
		t.Fatalf("a retried stall is not told: %q", r.left)
	}
	// The same signature fails again: it goes to its actor, not another retry.
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(ctx)
	if len(r.retried) != 1 || len(r.left["demo"]) != 1 {
		t.Fatalf("second round: retried %q left %q", r.retried, r.left)
	}
}

func TestStallAutoRetryNeedsUnrelatedFailureAndAdvancedMain(t *testing.T) {
	for name, tc := range map[string]struct {
		judge fakeJudge
		on    bool
	}{
		"diff touches the failing tests": {fakeJudge{false, true}, true},
		"main did not advance":           {fakeJudge{true, false}, true},
		"switched off":                   {fakeJudge{true, true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStallRig(t)
			r.judge, r.s.AutoRetry = tc.judge, tc.on
			r.req("R-demo-1", handedOff, "[]")
			r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：x", "蓝图状态机 hold_ci")
			r.clk.Advance(2 * time.Hour)
			r.s.Tick(context.Background())
			if len(r.retried) != 0 || len(r.left["demo"]) != 1 {
				t.Fatalf("retried %q left %q", r.retried, r.left)
			}
		})
	}
}

func TestStallUntouched(t *testing.T) {
	failing := []string{"TestPriceTotal", "internal/billing"}
	for name, tc := range map[string]struct {
		failing, changed []string
		want             bool
	}{
		"unrelated files":        {failing, []string{"docs/readme.md", "internal/web/page.go"}, true},
		"same file stem":         {failing, []string{"internal/x/price_test.go"}, false},
		"same package dir":       {failing, []string{"internal/billing/tax.go"}, false},
		"no failing tests known": {nil, []string{"a.go"}, false},
	} {
		if got := Untouched(tc.failing, tc.changed); got != tc.want {
			t.Errorf("%s: Untouched = %v, want %v", name, got, tc.want)
		}
	}
}

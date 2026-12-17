package mirror

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// fakeOps answers the two operations from scripts and counts the calls.
type fakeOps struct {
	changed   map[string]bool // repo -> OP-18 answer
	changeErr map[string]error
	res       map[string]ops.MirrorResult
	mirrorErr map[string]error
	looks     map[string]int
	queries   map[string]int
}

func newFake() *fakeOps {
	return &fakeOps{changed: map[string]bool{}, changeErr: map[string]error{}, res: map[string]ops.MirrorResult{},
		mirrorErr: map[string]error{}, looks: map[string]int{}, queries: map[string]int{}}
}

func (f *fakeOps) PRRecentChanged(_ context.Context, _ ops.Call, r ops.Repo) (bool, error) {
	f.looks[r.String()]++
	return f.changed[r.String()], f.changeErr[r.String()]
}

func (f *fakeOps) PRMirror(_ context.Context, _ ops.Call, r ops.Repo) (ops.MirrorResult, error) {
	f.queries[r.String()]++
	return f.res[r.String()], f.mirrorErr[r.String()]
}

type rig struct {
	t   *testing.T
	m   *Mirror
	f   *fakeOps
	clk *clock.Fake
	db  *sqlite.DB
}

func t0() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }

func newRig(t *testing.T) *rig {
	t.Helper()
	clk := clock.NewFake(t0())
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := newFake()
	return &rig{t: t, f: f, clk: clk, db: st.Work, m: &Mirror{DB: st.Work, Ops: f, Clock: clk}}
}

func acme() Target { return Target{Project: "widgets", Repo: ops.Repo{Owner: "acme", Name: "widgets"}} }

func pr(n int, state, ci, updated string) ops.MirrorPR {
	return ops.MirrorPR{Number: n, Title: "t", URL: "https://github.example/acme/widgets/pull/1", State: state, CI: ci,
		HeadBranch: "foreman/r1", UpdatedAt: updated, CreatedAt: updated}
}

func (r *rig) sync(ts ...Target) {
	r.t.Helper()
	r.m.Sync(context.Background(), ts)
}

type syncRow struct{ try, ok, full, errText, backoff string }

func (r *rig) syncRow(repo string) syncRow {
	r.t.Helper()
	var s syncRow
	err := r.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT last_try_at, last_ok_at, last_full_at, last_error, backoff_until FROM gh_sync WHERE repo = ?`, repo).
			Scan(&s.try, &s.ok, &s.full, &s.errText, &s.backoff)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r *rig) pulls(repo string) map[int]ops.MirrorPR {
	r.t.Helper()
	out := map[int]ops.MirrorPR{}
	err := r.db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT number, title, state, ci, review, updated_at, synced_at FROM gh_pulls WHERE repo = ?`, repo)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p ops.MirrorPR
			var synced string
			if err := rows.Scan(&p.Number, &p.Title, &p.State, &p.CI, &p.Review, &p.UpdatedAt, &synced); err != nil {
				return err
			}
			p.ClosedAt = synced // the test reads synced_at through ClosedAt
			out[p.Number] = p
		}
		return rows.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// The first look has no cache: it reads the repository whatever the detector
// says, stores every PR and records when it happened.
func TestMirrorFirstSyncStoresPrs(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{Remaining: 4990, Limit: 5000, PRs: []ops.MirrorPR{
		pr(7, "open", "pending", "2026-12-02T10:00:00Z"), pr(6, "merged", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	got := r.pulls("acme/widgets")
	if len(got) != 2 || got[7].State != "open" || got[7].CI != "pending" || got[6].State != "merged" {
		t.Fatalf("rows = %+v", got)
	}
	s := r.syncRow("acme/widgets")
	if s.ok != stamp(t0()) || s.full != stamp(t0()) || s.errText != "" || s.backoff != "" {
		t.Fatalf("gh_sync = %+v", s)
	}
}

// Within the interval nothing is asked of GitHub.
func TestMirrorWaitsForTheInterval(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "merged", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	r.clk.Advance(Interval - time.Second)
	r.sync(acme())
	if r.f.looks["acme/widgets"] != 0 || r.f.queries["acme/widgets"] != 1 {
		t.Fatalf("calls = %d looks, %d queries", r.f.looks["acme/widgets"], r.f.queries["acme/widgets"])
	}
}

// A 304 on the change detector with nothing pending costs no GraphQL; the
// attempt still counts as a successful look.
func TestMirrorSkipsGraphqlWhenUnchanged(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "open", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	r.clk.Advance(Interval)
	r.f.changed["acme/widgets"] = false
	r.sync(acme())
	if r.f.queries["acme/widgets"] != 1 {
		t.Fatalf("graphql ran on a 304: %d", r.f.queries["acme/widgets"])
	}
	s := r.syncRow("acme/widgets")
	if s.ok != stamp(t0().Add(Interval)) || s.full != stamp(t0()) {
		t.Fatalf("gh_sync = %+v", s)
	}
	// A changed repository is read again.
	r.clk.Advance(Interval)
	r.f.changed["acme/widgets"] = true
	r.sync(acme())
	if r.f.queries["acme/widgets"] != 2 {
		t.Fatalf("graphql did not run on a change: %d", r.f.queries["acme/widgets"])
	}
}

// A finished CI run does not change updated_at, so an open PR with pending CI
// is read again although the detector says nothing changed.
func TestMirrorRereadsWhileCiIsPending(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "open", "pending", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	r.clk.Advance(Interval)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "open", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	if r.f.queries["acme/widgets"] != 2 {
		t.Fatalf("graphql runs = %d", r.f.queries["acme/widgets"])
	}
	if got := r.pulls("acme/widgets")[1].CI; got != "success" {
		t.Fatalf("ci = %q, the finished run was not picked up", got)
	}
}

// An hour after the last full read the repository is read again.
func TestMirrorFullRefreshEveryHour(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "merged", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	for range FullEvery / Interval {
		r.clk.Advance(Interval)
		r.sync(acme())
	}
	if r.f.queries["acme/widgets"] != 2 {
		t.Fatalf("graphql runs after an hour = %d, want 2", r.f.queries["acme/widgets"])
	}
}

// A failed look is recorded for the page and leaves the earlier rows and the
// last success time alone; one repository failing does not stop the next.
func TestMirrorErrorKeepsRowsAndLastSuccess(t *testing.T) {
	r := newRig(t)
	other := Target{Project: "gears", Repo: ops.Repo{Owner: "acme", Name: "gears"}}
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "open", "success", "2026-12-01T09:00:00Z")}}
	r.f.res["acme/gears"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(2, "open", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme(), other)
	r.clk.Advance(Interval)
	r.f.changeErr["acme/widgets"] = errors.New("github: 502 bad gateway")
	r.f.changed["acme/gears"] = true
	r.sync(acme(), other)
	s := r.syncRow("acme/widgets")
	if s.errText != "github: 502 bad gateway" || s.ok != stamp(t0()) || s.try != stamp(t0().Add(Interval)) {
		t.Fatalf("gh_sync = %+v", s)
	}
	if len(r.pulls("acme/widgets")) != 1 {
		t.Fatal("rows lost on a failed look")
	}
	if g := r.syncRow("acme/gears"); g.errText != "" || g.ok != stamp(t0().Add(Interval)) {
		t.Fatalf("other repo = %+v", g)
	}
	// The next success clears the error.
	r.clk.Advance(Interval)
	r.f.changeErr["acme/widgets"] = nil
	r.sync(acme())
	if s = r.syncRow("acme/widgets"); s.errText != "" || s.ok != stamp(t0().Add(2*Interval)) {
		t.Fatalf("gh_sync after recovery = %+v", s)
	}
}

// Below a fifth of the limit the mirror stops until the limit resets.
func TestMirrorBacksOffWhenRateLimitIsLow(t *testing.T) {
	r := newRig(t)
	reset := t0().Add(40 * time.Minute)
	r.f.res["acme/widgets"] = ops.MirrorResult{Remaining: 900, Limit: 5000, ResetAt: reset,
		PRs: []ops.MirrorPR{pr(1, "open", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	if s := r.syncRow("acme/widgets"); s.backoff != stamp(reset) {
		t.Fatalf("backoff = %q, want %s", s.backoff, stamp(reset))
	}
	r.f.changed["acme/widgets"] = true
	r.clk.Advance(30 * time.Minute)
	r.sync(acme())
	if r.f.queries["acme/widgets"] != 1 || r.f.looks["acme/widgets"] != 0 {
		t.Fatal("asked GitHub during the backoff")
	}
	r.clk.Advance(10 * time.Minute)
	r.f.res["acme/widgets"] = ops.MirrorResult{Remaining: 4990, Limit: 5000, PRs: []ops.MirrorPR{pr(1, "open", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	if r.f.queries["acme/widgets"] != 2 || r.syncRow("acme/widgets").backoff != "" {
		t.Fatalf("did not resume after the reset: %+v", r.syncRow("acme/widgets"))
	}
}

// A rate limit error from GitHub itself backs off until its reset time.
func TestMirrorBacksOffOnRateLimitError(t *testing.T) {
	r := newRig(t)
	reset := t0().Add(20 * time.Minute)
	r.f.mirrorErr["acme/widgets"] = client.RateLimited{Reset: reset}
	r.sync(acme())
	s := r.syncRow("acme/widgets")
	if s.backoff != stamp(reset) || s.errText == "" {
		t.Fatalf("gh_sync = %+v", s)
	}
}

// A row is rewritten only when it changed, so synced_at tells when it last did.
func TestMirrorUpsertsOnlyOnChange(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{
		pr(1, "open", "pending", "2026-12-01T09:00:00Z"), pr(2, "merged", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	r.clk.Advance(Interval)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{
		pr(1, "open", "success", "2026-12-01T09:00:00Z"), pr(2, "merged", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	got := r.pulls("acme/widgets")
	if got[1].ClosedAt != stamp(t0().Add(Interval)) || got[1].CI != "success" {
		t.Fatalf("changed row = %+v", got[1])
	}
	if got[2].ClosedAt != stamp(t0()) {
		t.Fatalf("unchanged row was rewritten: synced_at = %s", got[2].ClosedAt)
	}
}

// Closed and merged PRs older than the retention are dropped; open ones stay.
func TestMirrorPrunesOldClosedPrs(t *testing.T) {
	r := newRig(t)
	old := stamp(t0().Add(-Retain - time.Hour))
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{
		pr(1, "merged", "success", old), pr(2, "open", "success", old), pr(3, "closed", "none", stamp(t0().Add(-time.Hour)))}}
	r.sync(acme())
	got := r.pulls("acme/widgets")
	if _, ok := got[1]; ok || len(got) != 2 || got[2].State != "open" {
		t.Fatalf("rows after prune = %+v", got)
	}
}

// A PR that is no longer open is rewritten as merged or closed.
func TestMirrorOpenPrThatMergedIsUpdated(t *testing.T) {
	r := newRig(t)
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "open", "success", "2026-12-01T09:00:00Z")}}
	r.sync(acme())
	r.clk.Advance(Interval)
	r.f.changed["acme/widgets"] = true
	r.f.res["acme/widgets"] = ops.MirrorResult{PRs: []ops.MirrorPR{pr(1, "merged", "success", "2026-12-02T12:03:00Z")}}
	r.sync(acme())
	if got := r.pulls("acme/widgets")[1].State; got != "merged" {
		t.Fatalf("state = %s", got)
	}
}

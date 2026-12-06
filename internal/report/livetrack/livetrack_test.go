package livetrack

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type rig struct {
	t   *testing.T
	clk *clock.Fake
	st  *sqlite.Stores
	tr  *Tracker
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &rig{t: t, clk: clk, st: st}
	r.tr = &Tracker{DB: st.Work, Clock: clk, Served: func(p string) bool { return p != "docsonly" }}
	return r
}

// merged inserts a requirement and the row bpexec writes when its PR merges.
func (r *rig) merged(id, title, sha string, files ...string) {
	r.t.Helper()
	seedReq(r.t, r.st.Work, id, title, model.HoldNone)
	err := r.st.Work.Write(context.Background(), func(tx *sql.Tx) error {
		fj, _ := json.Marshal(files)
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES (?, ?, ?, ?, ?)`,
			id, strings.Split(id, "-")[1], r.clk.Now().UTC().Format(timeLayout), sha, string(fj))
		return err
	})
	if err != nil {
		r.t.Fatalf("merged %s: %v", id, err)
	}
}

func (r *rig) row(id string) (state, how, commit string) {
	r.t.Helper()
	var c sql.NullString
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT state, how, live_commit FROM req_live WHERE req_id = ?`, id).Scan(&state, &how, &c)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return state, how, c.String
}

func titles(rs []Req) []string {
	var out []string
	for _, q := range rs {
		out = append(out, q.Title)
	}
	return out
}

func TestLiveMarksContainedRequirements(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-2", "改配置", "bbb", "internal/y/y.go")
	r.merged("R-other-1", "别的项目", "ccc", "internal/z.go")

	got, err := r.tr.MarkLive(ctx, "demo", "deadbeef", []string{"deadbeef", "aaa", "000"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "加缓存" {
		t.Fatalf("made live %v, want [加缓存]", titles(got))
	}
	if s, how, c := r.row("R-demo-1"); s != "live" || how != "deploy" || c != "deadbeef" {
		t.Fatalf("demo-1 = %s/%s/%s, want live/deploy/deadbeef", s, how, c)
	}
	for _, id := range []string{"R-demo-2", "R-other-1"} { // not in the deployed history / another project
		if s, _, _ := r.row(id); s != "pending" {
			t.Fatalf("%s state = %s, want pending", id, s)
		}
	}
	again, err := r.tr.MarkLive(ctx, "demo", "deadbeef", []string{"aaa"})
	if err != nil || len(again) != 0 {
		t.Fatalf("a second deploy of the same commit made live %v (%v), want nothing", titles(again), err)
	}
}

func TestLiveNoDeployPathsCompleteAtMerge(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "只改测试和文档", "aaa", "internal/x/x_test.go", "docs/dev/plan.md", "README.md")
	r.merged("R-demo-2", "改代码和测试", "bbb", "internal/x/x_test.go", "internal/x/x.go")
	r.merged("R-demo-3", "无文件信息", "ccc")
	r.merged("R-docsonly-1", "无服务的项目", "ddd", "internal/q.go")

	if err := r.tr.Classify(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][2]string{
		"R-demo-1": {"live", "no_deploy"}, "R-demo-2": {"pending", ""}, "R-demo-3": {"pending", ""}, "R-docsonly-1": {"live", "no_service"},
	} {
		if s, how, _ := r.row(id); s != want[0] || how != want[1] {
			t.Errorf("%s = %s/%s, want %s/%s", id, s, how, want[0], want[1])
		}
	}
}

func TestLiveNoDeployPathsConfigurable(t *testing.T) {
	r := newRig(t)
	r.tr.NoDeploy = func(string) []string { return []string{"examples/", "*.rst"} }
	r.merged("R-demo-1", "只改示例", "aaa", "examples/a/b.go", "notes.rst")
	r.merged("R-demo-2", "默认规则不再适用", "bbb", "docs/x.md")
	if err := r.tr.Classify(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s, how, _ := r.row("R-demo-1"); s != "live" || how != "no_deploy" {
		t.Errorf("demo-1 = %s/%s, want live/no_deploy", s, how)
	}
	if s, _, _ := r.row("R-demo-2"); s != "pending" {
		t.Errorf("demo-2 = %s, want pending (the project's rules replace the default)", s)
	}
}

func TestLiveOverdueAlarmOnceThenRecovered(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-2", "改配置", "bbb", "internal/y/y.go")

	if got, _ := r.tr.Overdue(ctx, 30*time.Minute); len(got) != 0 {
		t.Fatalf("overdue at merge time: %v", titles(got))
	}
	r.clk.Advance(31 * time.Minute)
	got, err := r.tr.Overdue(ctx, 30*time.Minute)
	if err != nil || len(got) != 2 {
		t.Fatalf("overdue = %v (%v), want both", titles(got), err)
	}
	if err := r.tr.MarkAlarmed(ctx, got); err != nil {
		t.Fatal(err)
	}
	if again, _ := r.tr.Overdue(ctx, 30*time.Minute); len(again) != 0 {
		t.Fatalf("the same cause alarmed again: %v", titles(again))
	}
	if rec, _ := r.tr.Recovered(ctx); len(rec) != 0 {
		t.Fatalf("recovered before any deploy: %v", titles(rec))
	}
	if _, err := r.tr.MarkLive(ctx, "demo", "d1", []string{"aaa", "bbb"}); err != nil {
		t.Fatal(err)
	}
	rec, err := r.tr.Recovered(ctx)
	if err != nil || len(rec) != 2 {
		t.Fatalf("recovered = %v (%v), want both", titles(rec), err)
	}
	if err := r.tr.MarkRecovered(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if rec, _ := r.tr.Recovered(ctx); len(rec) != 0 {
		t.Fatalf("recovered notice repeated: %v", titles(rec))
	}
}

func TestLiveUnliveListsPending(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.merged("R-demo-1", "加缓存", "aaa", "internal/x/x.go")
	r.merged("R-demo-2", "只改文档", "bbb", "README.md")
	_ = r.tr.Classify(ctx)
	got, err := r.tr.Unlive(ctx)
	if err != nil || len(got) != 1 || got[0].ID != "R-demo-1" || got[0].MergedAt.IsZero() {
		t.Fatalf("unlive = %+v (%v), want only demo-1 with a merge time", got, err)
	}
}

// TestLiveUnaffectedServiceNeverAlarms: a merge whose files are all outside the
// service's deploy paths is never deployed by the keeper, so it is complete at
// merge (no_deploy) with the same classification as test and document paths,
// and the alarm never names it (D-331).
func TestLiveUnaffectedServiceNeverAlarms(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.tr.Affected = func(_ string, files []string) bool {
		for _, f := range files {
			if strings.HasPrefix(f, "server/") {
				return true
			}
		}
		return false
	}
	r.merged("R-demo-1", "只改前端", "aaa", "web/app.js")
	r.merged("R-demo-2", "改服务端", "bbb", "server/main.go", "web/app.js")
	r.clk.Advance(2 * time.Hour)

	over, err := r.tr.Overdue(ctx, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(titles(over), "|"); got != "改服务端" {
		t.Fatalf("overdue %q, want only the one the service deploys", got)
	}
	if s, how, _ := r.row("R-demo-1"); s != "live" || how != "no_deploy" {
		t.Fatalf("R-demo-1 = %s/%s, want live/no_deploy", s, how)
	}
	if s, _, _ := r.row("R-demo-2"); s != "pending" {
		t.Fatalf("R-demo-2 = %s, want pending", s)
	}
}

// seedReq stores a submitted requirement with the sanctioned writer (C-01).
func seedReq(t *testing.T, db *sqlite.DB, id, title string, hold model.Hold) {
	t.Helper()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/x", Hold: hold, Status: model.StatusSubmitted, Size: model.SizeS, Spec: model.Spec{Title: title}}
	if err := state.InsertRequirement(context.Background(), db, req); err != nil {
		t.Fatal(err)
	}
}

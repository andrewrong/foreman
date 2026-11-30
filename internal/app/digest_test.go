package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/report/digest"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

const digestTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// digestRig is a real work.db and global.db, a real git remote with a
// tracked branch, and the digest the app wires over them.
type digestRig struct {
	t       *testing.T
	ctx     context.Context
	st      *sqlite.Stores
	clk     *clock.Fake
	loc     *time.Location
	home    string
	runs    int
	d       *digest.Digester
	tracked *Tracked
}

func (r *digestRig) exec(q string, args ...any) {
	r.t.Helper()
	err := r.st.Work.Write(r.ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		r.t.Fatalf("exec %q: %v", q, err)
	}
}

func ts(t time.Time) string { return t.UTC().Format(digestTimeLayout) }

func (r *digestRig) req(id string, mut ...func(*model.Requirement)) {
	r.t.Helper()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Spec: model.Spec{Title: "task " + id, Goal: "g", Change: []string{"c"}, Outcome: []model.Acceptance{
			{ID: "A1", EARS: "系统应当工作", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}},
		Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS}
	for _, m := range mut {
		m(&req)
	}
	if err := state.InsertRequirement(r.ctx, r.st.Work, req); err != nil {
		r.t.Fatal(err)
	}
}

func (r *digestRig) step(req string, typ model.StepType, st model.StepState, stage model.Stage) {
	r.t.Helper()
	s := model.Step{ReqID: req, Type: typ, Goal: "goal", Acceptance: []string{"A1"}, Touches: []string{"app"}, State: st, Stage: stage}
	if err := state.InsertStep(r.ctx, r.st.Work, r.clk, s); err != nil {
		r.t.Fatal(err)
	}
}

func (r *digestRig) run(req, role, outcome string, started, ended time.Time, cost float64) {
	r.t.Helper()
	r.runs++
	r.exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, usage)
		VALUES (?, ?, ?, 'ended', 1, 'x', 1, ?, ?, ?, ?)`, fmt.Sprintf("r%d", r.runs), req, role, ts(started), ts(ended), outcome,
		fmt.Sprintf(`{"cost_usd":%g}`, cost))
}

// newDigestRig seeds "demo" (served) and "fore" (tracking-only) and sets the
// clock to 2026-12-02 (Wednesday) 09:00 in a zone eight hours ahead of UTC.
func newDigestRig(t *testing.T, termsFile string) *digestRig {
	t.Helper()
	ctx := context.Background()
	loc := time.FixedZone("project", 8*3600)
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, loc)
	r := &digestRig{t: t, ctx: ctx, clk: clock.NewFake(now), loc: loc, home: t.TempDir()}
	var err error
	if r.st, err = sqlite.Open(ctx, filepath.Join(r.home, "db"), r.clk); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.st.Close() })
	if termsFile != "" {
		cfgDir := filepath.Join(r.home, schema.Dir)
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, schema.TermsFile), []byte(termsFile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.seedGit(now.AddDate(0, 0, -1).Add(-7 * time.Hour))
	a := &App{Tracked: []*Tracked{r.tracked}}
	r.d = &digest.Digester{Work: r.st.Work, Global: r.st.Global, Clock: r.clk, Loc: loc, Projects: []string{"demo", "fore"},
		Tracking: map[string]bool{"fore": true}, Trailers: a.trailers(nil),
		Quota: func(context.Context) []digest.Quota {
			return []digest.Quota{{Name: "model/week", Remaining: 42, ResetsAt: now.Add(48 * time.Hour)}}
		},
		Redact: func(text string) (string, int, error) { return RedactText(r.home, text) },
		Send:   func(context.Context, string) error { return nil }}
	return r
}

// seedGit makes a remote whose branch dev/v1 has one commit with a Req
// trailer for R-fore-1, made at the given time, and a mirror of it.
func (r *digestRig) seedGit(at time.Time) {
	r.t.Helper()
	root := r.t.TempDir()
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "home"), Clock: clock.NewFake(at),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		r.t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	for _, d := range []string{work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			r.t.Fatal(err)
		}
	}
	run := func(dir string, args ...string) {
		r.t.Helper()
		if _, err := g.Run(r.ctx, dir, args...); err != nil {
			r.t.Fatal(err)
		}
	}
	run("", "init", "--bare", "-b", "dev/v1", remote)
	run(work, "init", "-b", "dev/v1")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	run(work, "add", "-A")
	run(work, "commit", "-m", "unrelated work")
	if err := os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	run(work, "add", "-A")
	run(work, "commit", "-m", "finish the first tracked task\n\nReq: R-fore-1")
	run(work, "push", remote, "HEAD:refs/heads/dev/v1")
	m, err := session.CloneMirror(r.ctx, g, filepath.Join(root, "mirror.git"), remote)
	if err != nil {
		r.t.Fatal(err)
	}
	r.tracked = &Tracked{Name: "fore", Branch: "dev/v1", Mirror: m}
}

// seedRecords writes the situation of the digest test.
func (r *digestRig) seedRecords() {
	now := r.clk.Now()
	yesterday := now.AddDate(0, 0, -1)
	// R-demo-1 merged yesterday afternoon.
	r.req("R-demo-1")
	r.step("R-demo-1", model.StepBuild, model.StateDone, model.StageReview)
	r.step("R-demo-1", model.StepIntegrate, model.StateDone, model.StageMerge)
	r.exec(`INSERT INTO pull_requests (req_id, head_branch, state) VALUES ('R-demo-1', 'foreman/R-demo-1', 'merged')`)
	r.run("R-demo-1", "merge", "ok", yesterday.Add(5*time.Hour), yesterday.Add(6*time.Hour), 0)
	// R-demo-2 is being built; a coder Run started this morning.
	r.req("R-demo-2")
	r.step("R-demo-2", model.StepBuild, model.StateRunning, model.StageCode)
	r.run("R-demo-2", "coder", "ok", now.Add(-time.Hour), now.Add(-50*time.Minute), 0.5)
	// R-demo-3 has not moved for five days.
	r.req("R-demo-3")
	r.step("R-demo-3", model.StepBuild, model.StateQueued, model.StageCode)
	r.run("R-demo-3", "coder", "ok", now.AddDate(0, 0, -5), now.AddDate(0, 0, -5).Add(time.Minute), 1.25)
	// R-demo-4 waits for the owner (H1); R-demo-5 waits for the development session (H5).
	r.req("R-demo-4", func(q *model.Requirement) { q.Hold = model.HoldOwner })
	r.req("R-demo-5", func(q *model.Requirement) { q.Hold = model.HoldOwner })
	ask := func(id, req, h, what string) {
		r.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
			VALUES (?, ?, ?, ?, ?, 'c', 'k', '[{"id":"a","label":"A"},{"id":"b","label":"B"}]', 'a', 'open', ?, ?)`,
			id, req, h, req, what, ts(now), ts(now.Add(72*time.Hour)))
	}
	ask("Q-demo-1", "R-demo-4", "H1", "choose the database engine")
	ask("Q-demo-2", "R-demo-5", "H5", "rescues failed repeatedly")
	// The tracking-only project: R-fore-1 has its trailer, R-fore-2 does not.
	for _, title := range []string{"finish the first tracked task", "a task nobody committed yet"} {
		if _, err := state.AddTrackedRequirement(r.ctx, r.st.Work, "fore", title); err != nil {
			r.t.Fatal(err)
		}
	}
}

func TestDailyDigestFromRecords(t *testing.T) {
	r := newDigestRig(t, "")
	r.seedRecords()
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	section := func(project string) string {
		_, rest, ok := strings.Cut(text, "【"+project+"】")
		if !ok {
			t.Fatalf("no group for project %s:\n%s", project, text)
		}
		before, _, _ := strings.Cut(rest, "【")
		return before
	}
	demo, fore := section("demo"), section("fore")
	wantIn := func(where, group string, subs ...string) {
		t.Helper()
		for _, s := range subs {
			if !strings.Contains(group, s) {
				t.Errorf("%s: missing %q in:\n%s", where, s, group)
			}
		}
	}
	wantIn("demo", demo,
		"昨天合并（1）", "R-demo-1",
		"进行中（", "R-demo-2", "开发中，code 运行",
		"等你处理（1）", "Q-demo-1 H1", "choose the database engine",
		"超过 3 天无变化（1）", "[停滞] R-demo-3", "（5 天）",
		"今日 $0.50（1 次）", "本周 $0.50（2 次）") // R-demo-3's Run is last week (this Monday is 11-30)
	if strings.Contains(demo, "Q-demo-2") {
		t.Errorf("a technical hold (H5) is not waiting on the owner:\n%s", demo)
	}
	if strings.Contains(strings.Split(demo, "进行中")[1], "R-demo-1") {
		t.Errorf("a merged requirement is still listed in progress:\n%s", demo)
	}
	wantIn("fore", fore, "（只跟踪）", "昨天合并（1）", "R-fore-1 finish the first tracked task", "R-fore-2", "跟踪中")
	if strings.Contains(strings.Split(fore, "进行中")[1], "R-fore-1") {
		t.Errorf("a requirement with its trailer is still listed in progress:\n%s", fore)
	}
	wantIn("quota", text, "模型额度", "model/week 剩余 42%", "12-04 09:00")

	// Nothing moves for R-fore-2; four days later the digest marks it, counting
	// from the first time it saw the requirement.
	r.clk.Advance(4 * 24 * time.Hour)
	later, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(later, "[停滞] R-fore-2") {
		t.Errorf("a tracking-only requirement without any record never turns stalled:\n%s", later)
	}
}

func TestTrackingOnlyReqsComeFromTrailersAndReqAdd(t *testing.T) {
	r := newDigestRig(t, "")
	a := &App{Stores: r.st, Tracked: []*Tracked{r.tracked}}
	if _, err := a.AddRequirement(r.ctx, "demo", "not allowed"); err == nil {
		t.Fatal("req add accepted a project that is not tracking-only")
	}
	msg, err := a.AddRequirement(r.ctx, "fore", "write the digest")
	if err != nil || !strings.Contains(msg, "R-fore-1") || !strings.Contains(msg, "Req: R-fore-1") {
		t.Fatalf("req add = %q, %v", msg, err)
	}
	got, err := readTrailers(r.ctx, r.tracked)
	if err != nil || len(got) != 1 || got[0].ReqID != "R-fore-1" {
		t.Fatalf("trailers = %+v, %v", got, err)
	}
	if want := r.clk.Now().AddDate(0, 0, -1).Add(-7 * time.Hour); !got[0].At.Equal(want) {
		t.Fatalf("trailer commit time %s, want %s", got[0].At, want)
	}
}

func TestDigestRedactsLocalTerms(t *testing.T) {
	r := newDigestRig(t, "# owner terms\nacct-alpha\nZETATICKER\n")
	r.req("R-demo-2")
	r.step("R-demo-2", model.StepBuild, model.StateRunning, model.StageCode)
	r.req("R-demo-4", func(q *model.Requirement) { q.Hold = model.HoldOwner })
	r.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
		VALUES ('Q-demo-1', 'R-demo-4', 'H1', 'R-demo-4', 'sell the zetaticker position?', 'c', 'k',
		'[{"id":"a","label":"A"},{"id":"b","label":"B"}]', 'a', 'open', ?, ?)`, ts(r.clk.Now()), ts(r.clk.Now().Add(72*time.Hour)))
	// A requirement title and an ask text that name a private term, and a line
	// shaped like a local address (built here: privguard scans tracked files).
	r.req("R-demo-6", func(q *model.Requirement) { q.Spec.Title = "rebalance acct-alpha holdings" })
	r.step("R-demo-6", model.StepBuild, model.StateQueued, model.StageCode)
	r.req("R-demo-7", func(q *model.Requirement) { q.Spec.Title = "ping " + "192.168." + "1.20:9000" })
	r.step("R-demo-7", model.StepBuild, model.StateQueued, model.StageCode)
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"acct-alpha", "zetaticker", "ZETATICKER", "192.168."} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(leak)) {
			t.Fatalf("digest still holds %q:\n%s", leak, text)
		}
	}
	if n := strings.Count(text, privguard.Placeholder); n != 3 {
		t.Fatalf("placeholder lines = %d, want 3:\n%s", n, text)
	}
	if !strings.Contains(text, "注：3 行含敏感内容，已隐去") {
		t.Fatalf("no redaction notice:\n%s", text)
	}
	if !strings.Contains(text, "R-demo-2") {
		t.Fatalf("an unrelated line was lost:\n%s", text)
	}
	// `foreman status` goes through the same list and counts the lines.
	status := "line one\nholds ACCT-ALPHA here\nline three\n"
	out, n, err := RedactText(r.home, status)
	if err != nil || n != 1 || strings.Contains(out, "ACCT") || !strings.Contains(RedactNotice(n), "1 行") {
		t.Fatalf("status text %q (%d lines), err %v", out, n, err)
	}
	// An unreadable terms file stops the digest instead of leaking.
	if err := os.Chmod(filepath.Join(r.home, schema.Dir, schema.TermsFile), 0); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if _, err := r.d.Build(r.ctx); err == nil {
			t.Fatal("the digest was built although the terms file cannot be read")
		}
	}
}

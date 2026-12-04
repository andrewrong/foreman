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

	"github.com/andrewrong/foreman/internal/api/server"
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
	app     *App
	g       *wsgit.Runner
	remote  string
	work    string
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
	r.app = &App{Stores: r.st, Tracked: []*Tracked{r.tracked}}
	r.d = &digest.Digester{Work: r.st.Work, Global: r.st.Global, Clock: r.clk, Loc: loc, Projects: []string{"demo", "fore"},
		Tracking: map[string]bool{"fore": true},
		Quota: func(context.Context) []digest.Quota {
			return []digest.Quota{{Name: "model/week", Remaining: 42, ResetsAt: now.Add(48 * time.Hour)}}
		},
		Redact: RedactSecrets,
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
	r.g, r.remote, r.work = g, remote, work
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

// commitTrailer adds a commit with a Req trailer to the remote's tracked
// branch, made at the given time.
func (r *digestRig) commitTrailer(at time.Time, id string) {
	r.t.Helper()
	g := r.g.WithEnv(fmt.Sprintf("GIT_AUTHOR_DATE=@%d +0000", at.Unix()), fmt.Sprintf("GIT_COMMITTER_DATE=@%d +0000", at.Unix()))
	if err := os.WriteFile(filepath.Join(r.work, id+".txt"), []byte(id), 0o600); err != nil {
		r.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "work\n\nReq: " + id}, {"push", r.remote, "HEAD:refs/heads/dev/v1"}} {
		if _, err := g.Run(r.ctx, r.work, args...); err != nil {
			r.t.Fatal(err)
		}
	}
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
	r.run("R-demo-2", "coder", "ok", yesterday.Add(2*time.Hour), yesterday.Add(3*time.Hour), 0.5)
	r.run("R-demo-2", "coder", "ok", now.Add(-time.Hour), now.Add(-50*time.Minute), 2) // today: in the week, not in "yesterday"
	// R-demo-3 has not moved for five days.
	r.req("R-demo-3")
	r.step("R-demo-3", model.StepBuild, model.StateQueued, model.StageCode)
	r.run("R-demo-3", "coder", "ok", now.AddDate(0, 0, -5), now.AddDate(0, 0, -5).Add(time.Minute), 1.25)
	// R-demo-4 waits for the owner (H1); R-demo-5 waits for the development session (H5).
	r.req("R-demo-4", func(q *model.Requirement) { q.Hold = model.HoldOwner })
	r.req("R-demo-5", func(q *model.Requirement) { q.Hold = model.HoldOwner })
	r.step("R-demo-5", model.StepBuild, model.StateRunning, model.StageCheck)
	ask := func(id, req, h, what string) {
		r.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline)
			VALUES (?, ?, ?, ?, ?, 'c', 'k', '[{"id":"a","label":"A"},{"id":"b","label":"B"}]', 'a', 'open', ?, ?)`,
			id, req, h, strings.Replace(req, "R-demo-5", "R-demo-5/S1", 1), what, ts(now), ts(now.Add(72*time.Hour)))
	}
	ask("Q-demo-1", "R-demo-4", "H1", "choose the database engine")
	ask("Q-demo-2", "R-demo-5", "H5", "rescues failed repeatedly")
	// The tracking-only project: R-fore-1 has its trailer, R-fore-2 does not.
	for _, title := range []string{"finish the first tracked task", "a task nobody committed yet"} {
		if _, err := state.AddTrackedRequirement(r.ctx, r.st.Work, "fore", title); err != nil {
			r.t.Fatal(err)
		}
	}
	r.app.SyncTracked(r.ctx, r.clk, nil) // what the hourly job does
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
		"费用 昨天 $0.50（2 次）", "本周 $2.50（3 次）") // today's $2 counts in the week only; R-demo-3 is last week (this Monday is 11-30)
	if strings.Contains(demo, "Q-demo-2") {
		t.Errorf("a technical hold (H5) is not waiting on the owner:\n%s", demo)
	}
	// D-144: the owner is still told, in one line without options.
	wantIn("technical hold", demo, "开发会话处理中：R-demo-5 卡在 S1 CI（H5，自 09:00）")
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

func TestTrackingOnlyReqDoneFromTrailer(t *testing.T) {
	r := newDigestRig(t, "")
	if _, err := r.app.AddRequirement(r.ctx, "demo", "not allowed"); err == nil {
		t.Fatal("req add accepted a project that is not tracking-only")
	}
	var ids []string
	for _, title := range []string{"first", "second", "third"} {
		msg, err := r.app.AddRequirement(r.ctx, "fore", title)
		if err != nil || !strings.Contains(msg, "Req: R-fore-") {
			t.Fatalf("req add = %q, %v", msg, err)
		}
		ids = append(ids, "R-fore-"+fmt.Sprint(len(ids)+1))
	}
	done := func() map[string]string {
		got := map[string]string{}
		err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(r.ctx, `SELECT req_id, committed_at FROM tracked_done`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id, at string
				if err := rows.Scan(&id, &at); err != nil {
					return err
				}
				got[id] = at
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Startup run: the seed commit names R-fore-1 (made yesterday 02:00).
	r.app.SyncTracked(r.ctx, r.clk, nil)
	want := ts(r.clk.Now().AddDate(0, 0, -1).Add(-7 * time.Hour))
	if got := done(); len(got) != 1 || got["R-fore-1"] != want {
		t.Fatalf("tracked_done = %v, want only R-fore-1 at %s", got, want)
	}
	// A trailer for an id with no requirement is ignored; one for R-fore-2 lands
	// on the remote, but the job does not look again within the hour.
	r.commitTrailer(r.clk.Now(), "R-fore-77")
	r.commitTrailer(r.clk.Now(), "R-fore-2")
	r.clk.Advance(59 * time.Minute)
	r.app.SyncTracked(r.ctx, r.clk, nil)
	if got := done(); len(got) != 1 {
		t.Fatalf("the scan ran again within the hour: %v", got)
	}
	r.clk.Advance(time.Minute)
	r.app.SyncTracked(r.ctx, r.clk, nil)
	got := done()
	if len(got) != 2 || got["R-fore-2"] == "" || got["R-fore-77"] != "" {
		t.Fatalf("tracked_done after the hour = %v, want R-fore-1 and R-fore-2", got)
	}
	// `foreman status` no longer lists the finished ones as active.
	st, err := server.Collect(r.ctx, r.st.Work, r.clk.Now(), r.loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Requirements) != 1 || st.Requirements[0].ID != ids[2] {
		t.Fatalf("active requirements = %+v, want only %s", st.Requirements, ids[2])
	}
	// The digest lists R-fore-1 under merged yesterday and R-fore-3 in progress.
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, fore, _ := strings.Cut(text, "【fore】")
	merged, progress, _ := strings.Cut(fore, "进行中")
	if !strings.Contains(merged, "昨天合并（1）") || !strings.Contains(merged, "R-fore-1") || strings.Contains(merged, "R-fore-2") {
		t.Fatalf("merged yesterday wrong:\n%s", fore)
	}
	if strings.Contains(progress, "R-fore-1") || strings.Contains(progress, "R-fore-2") || !strings.Contains(progress, "R-fore-3") {
		t.Fatalf("in progress wrong:\n%s", fore)
	}
}

// test:digest-redacts-only-secrets (D-132): the digest and foreman status are
// read only by the owner, so a line holding a secret is replaced and
// everything else (account names, terms, addresses) stays visible.
func TestDigestRedactsOnlySecrets(t *testing.T) {
	r := newDigestRig(t, "# owner terms\nacct-alpha\n")
	token := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a" // built at run time: privguard scans tracked files
	r.req("R-demo-2")
	r.step("R-demo-2", model.StepBuild, model.StateRunning, model.StageCode)
	r.req("R-demo-6", func(q *model.Requirement) { q.Spec.Title = "rebalance acct-alpha holdings" })
	r.step("R-demo-6", model.StepBuild, model.StateQueued, model.StageCode)
	r.req("R-demo-7", func(q *model.Requirement) { q.Spec.Title = "rotate " + token })
	r.step("R-demo-7", model.StepBuild, model.StateQueued, model.StageCode)
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, token) {
		t.Fatalf("digest still holds the token:\n%s", text)
	}
	if n := strings.Count(text, privguard.Placeholder); n != 1 {
		t.Fatalf("placeholder lines = %d, want 1:\n%s", n, text)
	}
	if !strings.Contains(text, "acct-alpha") || !strings.Contains(text, "R-demo-2") {
		t.Fatalf("a line the owner needs was lost:\n%s", text)
	}
	status := "line one\nholds " + token + " here\nacct-alpha stays\n"
	out, n, err := RedactSecrets(status)
	if err != nil || n != 1 || strings.Contains(out, token) || !strings.Contains(out, "acct-alpha") || !strings.Contains(RedactNotice(n), "1 行") {
		t.Fatalf("status text %q (%d lines), err %v", out, n, err)
	}
}

// D-143: the app reads merges-since-plan.md and the doc drift of the tracked
// branch from the mirror.
func TestDocsStatusFromTrackedMirror(t *testing.T) {
	r := newDigestRig(t, "")
	run := func(args ...string) {
		t.Helper()
		if _, err := r.g.Run(r.ctx, r.work, args...); err != nil {
			t.Fatal(err)
		}
	}
	put := func(name, body string) {
		t.Helper()
		p := filepath.Join(r.work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		run("add", "-A")
		run("commit", "-m", "change "+name)
	}
	put("docs/dev/plan.md", "plan, see internal/gone/old.go\n")
	for _, b := range []string{"t1", "t2"} {
		run("checkout", "-b", b)
		put(b+".txt", b)
		run("checkout", "dev/v1")
		run("merge", "--no-ff", "-m", "merge "+b, b)
	}
	run("push", r.remote, "HEAD:refs/heads/dev/v1")
	if err := r.tracked.Mirror.Update(r.ctx); err != nil {
		t.Fatal(err)
	}
	st, err := docsOf(r.ctx, r.tracked)
	if err != nil || st.Lag != 2 || len(st.Drift) != 1 || !strings.Contains(st.Drift[0], "internal/gone/old.go") {
		t.Fatalf("docs status = %+v, err %v; want lag 2 and one drift on internal/gone/old.go", st, err)
	}
}

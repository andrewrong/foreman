package loop

import (
	"context"
	"database/sql"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
)

const (
	runsGet  = "GET /repos/acme/widgets/actions/runs"
	redSHA   = "0123456789abcdef0123456789abcdef01234567"
	greenSHA = "89abcdef0123456789abcdef0123456789abcdef"
)

// baseRun is one push run of the default branch; an empty conclusion is a run in progress.
func baseRun(id int64, sha, conclusion string) ops.Run {
	r := ops.Run{ID: id, Name: "serve", Status: "completed", Conclusion: conclusion, Event: "push", HeadBranch: "main", HeadSHA: sha}
	if conclusion == "" {
		r.Status = "in_progress"
	}
	return r
}

func (w *ciWorld) setBase(runs ...ops.Run) { w.Gh.Set(func() { w.Gh.BaseRuns = runs }) }

// fixes is the ids of the requirements filed for the red base commit sha.
func (w *ciWorld) fixes(t *testing.T, sha string) []string {
	t.Helper()
	var ids []string
	err := w.App.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM requirements WHERE base_fix_sha = ?`, sha)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// quietBaseWorld is a fully covered project with nothing to do: no requirement,
// so no scheduler step ever asks GitHub about the default branch.
func quietBaseWorld(t *testing.T, tune func(*app.Config)) *ciWorld {
	t.Helper()
	w := newCIWorldTuned(t, noSeed, tune)
	w.covered.Store(true)
	return w
}

// test:base-ci-poll (D-371): the daemon asks for the default branch's runs every
// five minutes with nothing at merge, reuses the ETag, and files one fix
// requirement per red commit, across a restart too.
func TestBaseCiPoll(t *testing.T) {
	t.Parallel()
	w := quietBaseWorld(t, nil)
	w.setBase(baseRun(1, greenSHA, "success"))
	sv := serve(t, w.App, w.Cfg, w.Clk, time.Minute, nil)
	<-sv.ticks
	if n := w.Gh.Count(runsGet); n != 1 {
		t.Fatalf("first tick made %d run listings, want 1", n)
	}
	for range 4 {
		sv.step(time.Minute)
	}
	if n := w.Gh.Count(runsGet); n != 1 {
		t.Fatalf("%d run listings within five minutes, want 1", n)
	}
	sv.step(time.Minute)
	var revalidated int
	var perPage string
	w.Gh.Set(func() { revalidated, perPage = w.Gh.Revalidated, w.Gh.BasePerPage })
	if n := w.Gh.Count(runsGet); n != 2 || revalidated != 1 || perPage != "10" {
		t.Fatalf("after five minutes: %d listings, %d not modified, per_page %q; want 2, 1, 10", n, revalidated, perPage)
	}

	w.setBase(baseRun(2, redSHA, "failure"), baseRun(1, greenSHA, "success"))
	sv.step(5 * time.Minute)
	got := w.fixes(t, redSHA)
	if len(got) != 1 {
		t.Fatalf("fix requirements of the red commit = %q, want one", got)
	}
	sv.step(5 * time.Minute)
	sv.stop()
	w.restart()
	again := serve(t, w.App, w.Cfg, w.Clk, time.Minute, nil)
	<-again.ticks
	if got := w.fixes(t, redSHA); len(got) != 1 {
		t.Fatalf("after a restart fix requirements = %q, want still one", got)
	}
}

// D-371: pipeline.base_poll_interval sets the pace.
func TestBaseCiPollConfiguredInterval(t *testing.T) {
	t.Parallel()
	w := quietBaseWorld(t, func(cfg *app.Config) {
		cfg.Pipeline = &schema.Pipeline{SessionResume: true, BasePollInterval: schema.Duration(20 * time.Minute)}
	})
	sv := serve(t, w.App, w.Cfg, w.Clk, 10*time.Minute, nil)
	<-sv.ticks
	sv.step(10 * time.Minute)
	if n := w.Gh.Count(runsGet); n != 1 {
		t.Fatalf("%d run listings after 10m of a 20m interval, want 1", n)
	}
	sv.step(10 * time.Minute)
	if n := w.Gh.Count(runsGet); n != 2 {
		t.Fatalf("%d run listings after 20m, want 2", n)
	}
}

// D-371: a project that is not served is not asked about.
func TestBaseCiPollSkipsAnUnservedProject(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, noSeed, func(cfg *app.Config) {
		cfg.CILive = func(string) schema.Project { return schema.Project{} } // the CI check has no row (OB-19)
	})
	if s.App.Onboard.Served("p") {
		t.Fatal("fixture: the project is served")
	}
	sv := serve(t, s.App, s.Cfg, s.Clk, 5*time.Minute, nil)
	<-sv.ticks
	sv.step(5 * time.Minute)
	if n := s.Gh.Count(runsGet); n != 0 {
		t.Fatalf("%d run listings for an unserved project, want 0", n)
	}
}

// D-371: a tracking_only project is not asked about, the served one beside it is.
func TestBaseCiPollSkipsATrackingOnlyProject(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, noSeed, func(cfg *app.Config) {
		cfg.Tracked = []app.TrackedConfig{{Name: "t", Remote: cfg.Remote, Branch: "main",
			Repo: ops.Repo{Owner: "acme", Name: "tracked"}}}
	})
	if len(s.App.Tracked) != 1 {
		t.Fatalf("fixture: %d tracked projects, want 1", len(s.App.Tracked))
	}
	sv := serve(t, s.App, s.Cfg, s.Clk, 5*time.Minute, nil)
	<-sv.ticks
	sv.step(5 * time.Minute)
	if n := s.Gh.Count("GET /repos/acme/tracked/actions/runs"); n != 0 {
		t.Fatalf("%d run listings for a tracking_only project, want 0", n)
	}
	if s.Gh.Count(runsGet) == 0 {
		t.Fatal("the served project was not polled either")
	}
}

// D-371: a listing GitHub never answers does not hold the loop.
func TestBaseCiPollDoesNotBlockTheLoop(t *testing.T) {
	t.Parallel()
	w := quietBaseWorld(t, nil)
	w.Gh.Set(func() { w.Gh.BaseHang = true })
	ctx, cancel := context.WithCancel(context.Background())
	ticks, done := make(chan struct{}, 100), make(chan error, 1)
	go func() {
		done <- w.App.Serve(ctx, w.Cfg, app.LoopOptions{Tick: time.Minute, Out: &SyncBuf{},
			OnTick: func(bool, error) { ticks <- struct{}{} }})
	}()
	<-ticks
	guard, stop := context.WithTimeout(context.Background(), tgWait) // hang-guard
	defer stop()
	for w.Gh.Count(runsGet) == 0 {
		if guard.Err() != nil {
			t.Fatal("the daemon never listed the default branch's runs")
		}
		runtime.Gosched()
	}
	w.Clk.Advance(6 * time.Minute) // due again, and still within the listing's time limit
	select {
	case <-ticks:
	case <-guard.Done():
		t.Fatal("the loop stopped ticking while the listing was unanswered")
	}
	if n := w.Gh.Count(runsGet); n != 1 {
		t.Errorf("%d listings while one is in flight, want 1", n)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// notices is the base notices among what the daemon sent the owner.
func (w *ciWorld) notices() []string {
	var out []string
	for _, s := range w.chat.all() {
		if strings.Contains(s, "默认分支") {
			out = append(out, s)
		}
	}
	return out
}

// test:base-red-notice-once (D-371): a default branch red for more than an hour
// gives the owner one notice per red streak, also across restarts and a second
// red commit; a green branch ends the streak.
func TestBaseRedNoticeOnce(t *testing.T) {
	t.Parallel()
	w := quietBaseWorld(t, nil)
	w.setBase(baseRun(2, redSHA, "failure"))
	sv := serve(t, w.App, w.Cfg, w.Clk, 5*time.Minute, nil)
	<-sv.ticks
	for range 12 {
		sv.step(5 * time.Minute)
	}
	if got := w.notices(); len(got) != 0 {
		t.Fatalf("notices after exactly one hour = %q, want none", got)
	}
	sv.stop()
	w.restart() // the streak's start is on disk
	sv = serve(t, w.App, w.Cfg, w.Clk, 5*time.Minute, nil)
	<-sv.ticks
	sv.step(5 * time.Minute)
	got := w.notices()
	ids := w.fixes(t, redSHA)
	if len(got) != 1 || len(ids) != 1 {
		t.Fatalf("notices %q, fix requirements %q, want one of each", got, ids)
	}
	for _, want := range []string{"项目 p", redSHA[:12], "1 小时 5 分钟", "serve", ids[0], "无需操作"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("notice lacks %q:\n%s", want, got[0])
		}
	}
	// A new run in progress and then a second red commit are the same streak.
	w.setBase(baseRun(3, greenSHA, ""), baseRun(2, redSHA, "failure"))
	sv.step(5 * time.Minute)
	w.setBase(baseRun(3, greenSHA, "failure"), baseRun(2, redSHA, "failure"))
	sv.step(2 * time.Hour)
	sv.stop()
	w.restart()
	sv = serve(t, w.App, w.Cfg, w.Clk, 5*time.Minute, nil)
	<-sv.ticks
	if got := w.notices(); len(got) != 1 {
		t.Fatalf("notices of one red streak = %q, want one", got)
	}
	// Green ends it; the next streak gets its own notice.
	w.setBase(baseRun(4, strings.Repeat("a", 40), "success"))
	sv.step(5 * time.Minute)
	w.setBase(baseRun(5, strings.Repeat("b", 40), "failure"))
	sv.step(5 * time.Minute)
	sv.step(65 * time.Minute)
	if got := w.notices(); len(got) != 2 || !strings.Contains(got[1], "bbbbbbbbbbbb") {
		t.Fatalf("notices after a second streak = %q, want a second one", got)
	}
}

// D-371: a fix requirement that needs the owner is said so in the notice; a merged one needs no notice.
func TestBaseRedNoticeSaysWhatTheOwnerMustDo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, sql string
		want      string // "" = no notice at all
	}{
		{"dropped", `UPDATE requirements SET dropped_reason = 'owner_drop' WHERE base_fix_sha = ?`, "需要你处理"},
		{"merged", `INSERT OR REPLACE INTO pull_requests (req_id, head_branch, state)
			SELECT id, branch, 'merged' FROM requirements WHERE base_fix_sha = ?`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := quietBaseWorld(t, nil)
			w.setBase(baseRun(2, redSHA, "failure"))
			sv := serve(t, w.App, w.Cfg, w.Clk, 5*time.Minute, nil)
			<-sv.ticks
			if len(w.fixes(t, redSHA)) != 1 {
				t.Fatal("no fix requirement was filed")
			}
			w.seedQueue(t, tc.sql, redSHA)
			sv.step(65 * time.Minute)
			got := w.notices()
			if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
				t.Fatalf("notices = %q, want %q", got, tc.want)
			}
		})
	}
}

package notice

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// termsWorld is two projects that require a word list, of which only p has
// one, with one requirement of each.
type termsWorld struct {
	a    *app.App
	cfg  app.Config
	list string // p's word list
	runs func(id string) int
	tick func(n int)
}

func newTermsWorld(t *testing.T) termsWorld {
	t.Helper()
	q := NewScriptQueue(t)
	for range 4 {
		q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
		q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	}
	cfg, clk := PipelineConfig(t, q, nil)
	cfg.RequireTerms = true
	cfg.More = []app.ProjectConfig{{Name: "q", Remote: cfg.Remote, Repo: cfg.Repo, L0: cfg.L0, RequireTerms: true}}
	list := app.ProjectTermsPath(cfg.Home, "p")
	if err := os.MkdirAll(strings.TrimSuffix(list, "p.terms.txt"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeList(t, list, "axolotl\n") // q's list is missing
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	insert := func(id string) {
		t.Helper()
		req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
			SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
			Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
				Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
					Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
		if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
			t.Fatal(err)
		}
	}
	runs := func(id string) (n int) {
		t.Helper()
		Query(t, a, `SELECT count(*) FROM runs WHERE req_id = '`+id+`'`, &n)
		return n
	}
	tick := func(n int) {
		t.Helper()
		for range n {
			if err := BpTick(t, a, clk, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert("R-p-1")
	insert("R-q-1")
	return termsWorld{a: a, cfg: cfg, list: list, runs: runs, tick: tick}
}

// TestRequiredTermsHoldsOnlyItsProject: a project whose declared word list is
// gone is held by itself, the others are dispatched, and writing the list back
// lifts the hold without a restart (D-692).
func TestRequiredTermsHoldsOnlyItsProject(t *testing.T) {
	t.Parallel()
	w := newTermsWorld(t)
	a, cfg, list, runs, tick := w.a, w.cfg, w.list, w.runs, w.tick
	tick(3) // p's coder is dispatched on the second
	if runs("R-p-1") == 0 || !a.Onboard.Served("p") {
		t.Fatalf("healthy project: %d runs, served %v: %q", runs("R-p-1"), a.Onboard.Served("p"), a.OnboardLines())
	}
	if n := runs("R-q-1"); n != 0 || a.Onboard.Served("q") {
		t.Errorf("project with no list: %d runs, served %v", n, a.Onboard.Served("q"))
	}
	status := strings.Join(a.OnboardLines(), "\n")
	for _, w := range []string{"q：不服务", "require_terms", "config/projects/q.terms.txt", "敏感词表缺失"} {
		if !strings.Contains(status, w) {
			t.Errorf("status lacks %q: %s", w, status)
		}
	}

	writeList(t, app.ProjectTermsPath(cfg.Home, "q"), "quokka\n")
	tick(3)
	if runs("R-q-1") == 0 || !a.Onboard.Served("q") || strings.Contains(strings.Join(a.OnboardLines(), "\n"), "require_terms") {
		t.Errorf("list restored, no restart: %d runs, served %v: %q", runs("R-q-1"), a.Onboard.Served("q"), a.OnboardLines())
	}
	// Emptied while running: held at once, the other one untouched.
	writeList(t, list, "# gone\n")
	if a.Onboard.Served("p") || !a.Onboard.Served("q") {
		t.Errorf("list emptied: p served %v, q served %v", a.Onboard.Served("p"), a.Onboard.Served("q"))
	}
}

// test:required-terms-broken-global-list-holds-all (D-708): with the global list
// broken every project holds, the development window is told once, nothing is
// handed off, and the repair alone resumes. A test of its own: together with the
// per-project one it took 60-62s on a loaded CI runner (D-268, D-737).
func TestRequiredTermsBrokenGlobalListHoldsAll(t *testing.T) {
	t.Parallel()
	w := newTermsWorld(t)
	a, cfg, tick := w.a, w.cfg, w.tick
	writeList(t, app.ProjectTermsPath(cfg.Home, "q"), "quokka\n")
	tick(1) // both have work under way
	states := func() (s string) {
		Query(t, a, `SELECT group_concat(id || ':' || COALESCE(json_extract(bp, '$.state'), '') || ':' || COALESCE(json_extract(bp, '$.errs'), 0), ' ') FROM requirements`, &s)
		return s
	}
	writeList(t, app.TermsPath(cfg.Home), "# gone\n")
	held := states()
	tick(20)
	if got := states(); got != held {
		t.Errorf("requirements moved while the list was broken: %s, was %s", got, held)
	}
	a.CheckOnboarding(context.Background()) // the daemon's background recheck
	a.CheckOnboarding(context.Background())
	if a.Onboard.Served("p") || a.Onboard.Served("q") {
		t.Errorf("global list emptied: p served %v, q served %v", a.Onboard.Served("p"), a.Onboard.Served("q"))
	}
	var notes, handoffs int
	var told int
	Query(t, a, `SELECT count(*) FROM notify_queue WHERE message LIKE '%sensitive-terms.txt%'`, &told)
	if told != 1 {
		t.Errorf("owner told %d times, want once", told)
	}
	Query(t, a, `SELECT count(*) FROM main_notes WHERE text LIKE '%sensitive-terms.txt%'`, &notes)
	Query(t, a, `SELECT count(*) FROM requirements WHERE status = 'handoff'`, &handoffs)
	if notes != 1 || handoffs != 0 {
		t.Errorf("%d notes and %d hand-offs, want 1 and 0", notes, handoffs)
	}
	writeList(t, app.TermsPath(cfg.Home), "okapi\n")
	if !a.Onboard.Served("p") || !a.Onboard.Served("q") {
		t.Errorf("global list restored: p served %v, q served %v", a.Onboard.Served("p"), a.Onboard.Served("q"))
	}
	tick(3) // not to the end: the coder dispatched for each is the resumption
	if got := states(); got == held || w.runs("R-p-1") == 0 || w.runs("R-q-1") == 0 {
		t.Errorf("not resumed after the repair: %s, %d and %d runs", got, w.runs("R-p-1"), w.runs("R-q-1"))
	}
}

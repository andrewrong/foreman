package failure

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const redRuns = `{"workflow_runs":[
 {"id":13,"name":"hygiene","status":"completed","conclusion":"success","head_branch":"main","head_sha":"s1"},
 {"id":12,"name":"ci-go","status":"completed","conclusion":"failure","head_branch":"main","head_sha":"s1"}]}`

const greenRuns = `{"workflow_runs":[
 {"id":14,"name":"ci-go","status":"completed","conclusion":"success","head_branch":"main","head_sha":"s2"},
 {"id":12,"name":"ci-go","status":"completed","conclusion":"failure","head_branch":"main","head_sha":"s1"}]}`

// RES-BASE end to end: a poll that finds a failed workflow run on the latest base
// sha creates one P0 nightly bug requirement whose text names the failing
// workflow and job and carries a log excerpt; the next poll of the same sha does
// not create another; a green base ends it.
func TestRedBaseCreatesFixRequirementFromPoll(t *testing.T) {
	ctx := context.Background()
	var runs atomic.Value
	runs.Store(redRuns)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/rate_limit":
			_, _ = w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":5000,"reset":1800003600}}}`))
		case p == "/repos/acme/widgets/pulls":
			_, _ = w.Write([]byte(`[]`))
		case p == "/repos/acme/widgets/actions/runs":
			_, _ = w.Write([]byte(runs.Load().(string)))
		case strings.HasSuffix(p, "/commits/s1/check-runs"):
			_, _ = w.Write([]byte(`{"check_runs":[{"id":7,"name":"go test (ubuntu)","status":"completed","conclusion":"failure","head_sha":"s1","check_suite":{"id":1}}]}`))
		case p == "/repos/acme/widgets/actions/jobs/7/logs":
			http.Redirect(w, r, "/blob/7", http.StatusFound)
		case p == "/blob/7":
			_, _ = fmt.Fprint(w, "2026-05-01T10:00:00Z ok\n2026-05-01T10:00:01Z --- FAIL: TestCart (0.00s)\n2026-05-01T10:00:01Z     cart_test.go:42: got 2 want 3\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	m := meter.NewStore()
	g := gate.New(gate.Options{Clock: clk, Config: meter.DefaultConfig(), Meters: m, Ledger: ledger.New()})
	o := ops.New(ops.Config{Client: client.New(client.Config{BaseURL: srv.URL, Token: "tok", Meters: m, Clock: clk}), Gate: g, Meters: m, Clock: clk})
	if err := o.EnsureFresh(ctx); err != nil {
		t.Fatal(err)
	}
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	drafts := lifecycle.New(lifecycle.Deps{DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: t.TempDir(),
		Names:   func() []string { return []string{"p"} },
		Resolve: func(id string) (string, bool) { return "p", model.ProjectOf(id) == "p" }})
	repo := ops.Repo{Owner: "acme", Name: "widgets"}
	o.OnBaseRed(repo, BaseRedHook(o, repo, "p", func() *lifecycle.Drafts { return drafts }))

	poll := func() {
		t.Helper()
		if _, err := o.Poll(ctx, ops.Call{}, ops.PollInput{Repo: repo, BaseBranch: "main", Active: true}); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	poll()
	var n int
	var id, kind, source, prio, sha, spec string
	err = stores.Work.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM requirements`).Scan(&n); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT id, kind, source, priority, base_fix_sha, spec FROM requirements`).Scan(&id, &kind, &source, &prio, &sha, &spec)
	})
	if err != nil || n != 1 {
		t.Fatalf("%d requirements after two polls of one red sha, err %v", n, err)
	}
	if kind != "bug" || source != "nightly" || prio != "P0" || sha != "s1" {
		t.Fatalf("kind=%s source=%s priority=%s base_fix_sha=%s", kind, source, prio, sha)
	}
	for _, want := range []string{"ci-go", "go test (ubuntu)", "--- FAIL: TestCart", "got 2 want 3"} {
		if !strings.Contains(spec, want) {
			t.Errorf("requirement text lacks %q:\n%s", want, spec)
		}
	}
	if strings.Contains(spec, "2026-05-01T") {
		t.Errorf("requirement text keeps log timestamps:\n%s", spec)
	}

	if rd, _ := m.Get("github/base-health/acme/widgets"); rd.Capacity != 0 {
		t.Fatalf("base health while red = %+v", rd)
	}
	runs.Store(greenRuns)
	poll()
	if rd, _ := m.Get("github/base-health/acme/widgets"); rd.Capacity != 1 {
		t.Fatalf("base health after a green push = %+v", rd)
	}
}

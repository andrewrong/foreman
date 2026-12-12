package failure

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// preflightRig is one project's Health over real stores with a scripted L0 run.
type preflightRig struct {
	t       *testing.T
	st      *sqlite.Stores
	clk     *clock.Fake
	h       *Health
	head    string
	tool    string // toolchain hash at head
	verdict stagecheck.Health
	runs    int
	ver     string // foreman version of the next daemon start
	cfg     string // project config identity of the next daemon start
}

func newPreflightRig(t *testing.T) *preflightRig {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &preflightRig{t: t, st: st, clk: clk, head: "aaaaaaaaaaaa", tool: "t1", ver: "v1", cfg: "cfg", verdict: stagecheck.Health{OK: true}}
	r.h = r.build()
	return r
}

// build is a daemon start: a fresh Health over the same global.db.
func (r *preflightRig) build() *Health {
	pf := Preflight{Work: r.st.Work, Clock: r.clk, Project: "p"}
	h := &Health{DB: r.st.Global, Clock: r.clk, Project: "p", Config: r.cfg, Version: r.ver, Enabled: true,
		Head:      func(context.Context) (string, bool, error) { return r.head, true, nil },
		Toolchain: func(context.Context, string) string { return r.tool },
		Run: func(context.Context, string) (stagecheck.Health, error) {
			r.runs++
			v := r.verdict
			v.Head = r.head
			return v, nil
		},
		OnFail: func(ctx context.Context, rec HealthRecord) {
			if err := pf.Report(ctx, rec); err != nil {
				r.t.Errorf("report: %v", err)
			}
		}}
	if err := h.Load(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	return h
}

// tick is the daemon's health tick: check when due.
func (r *preflightRig) tick() bool {
	r.t.Helper()
	ctx := context.Background()
	sha, due, err := r.h.Due(ctx)
	if err != nil || !due {
		return false
	}
	if _, err := r.h.Check(ctx, sha); err != nil {
		r.t.Fatal(err)
	}
	return true
}

func (r *preflightRig) rows(q string) (out []string) {
	r.t.Helper()
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rs, err := tx.Query(q)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var s string
			if err := rs.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rs.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func probeFailure() stagecheck.Health {
	return stagecheck.Health{Env: true, Command: []string{"mise", "exec", "--", "node", "--version"},
		Detail: "toolchain probe \"mise exec -- node --version\" failed", LogTail: "mise ERROR failed to install node@22\nerror sending request"}
}

// test:preflight-forced-after-start (D-384, D-411): a project that passed
// minutes ago on this very head and toolchain is checked again on the first
// tick after a daemon start of a different foreman version, once, and not
// again on the ticks after.
func TestPreflightForcedAfterStart(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	if !r.tick() || r.runs != 1 {
		t.Fatalf("first check: runs=%d", r.runs)
	}
	if r.tick() {
		t.Fatal("a second check ran on the same head in the same process")
	}
	r.ver = "v2"
	r.h = r.build() // foremand restarts with a new foreman
	if !r.tick() || r.runs != 2 {
		t.Fatalf("no preflight on the first tick after a restart (runs=%d)", r.runs)
	}
	if r.tick() {
		t.Error("the restart preflight ran twice")
	}
}

// test:preflight-on-toolchain-change (D-384): a changed hash of the toolchain
// files at head re-runs the preflight even though the last one passed minutes
// ago; a head that leaves them alone does not.
func TestPreflightOnToolchainChange(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	r.tick()
	r.head = "bbbbbbbbbbbb" // a code-only change
	if r.tick() {
		t.Fatal("a head with unchanged toolchain files re-ran the preflight within the day")
	}
	r.head, r.tool = "cccccccccccc", "t2" // mise.toml changed
	if !r.tick() || r.runs != 2 {
		t.Fatalf("toolchain change did not trigger a preflight (runs=%d)", r.runs)
	}
	if last := r.h.Last(); last == nil || last.Toolchain != "t2" {
		t.Errorf("record %+v lacks the toolchain hash", last)
	}
}

// test:preflight-failure-reaches-main-and-owner (D-384): a failing probe closes
// the dispatch gate, leaves ONE note for the main window (project, probe
// command, reason, log tail, within the note size) and ONE owner FYI ending in
// the no-action line; repeating the same failure after a restart adds nothing;
// a pass reopens the gate.
func TestPreflightFailureReachesMainAndOwner(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	r.verdict = probeFailure()
	r.tick()
	if r.h.Open() {
		t.Fatal("dispatch gate still open after a failed probe")
	}
	notes := r.rows(`SELECT from_window || '|' || text FROM main_notes WHERE status = 'open'`)
	if len(notes) != 1 {
		t.Fatalf("%d main notes, want 1: %q", len(notes), notes)
	}
	for _, want := range []string{"foreman|", "项目 p", "mise exec -- node --version", "failed to install node@22", "aaaaaaa", "无需操作"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("note lacks %q:\n%s", want, notes[0])
		}
	}
	if len(notes[0]) > 2100 {
		t.Errorf("note is %d bytes", len(notes[0]))
	}
	fyi := r.rows(`SELECT message FROM notify_queue WHERE kind = 'outcome_preflight'`)
	if len(fyi) != 1 || !strings.HasSuffix(fyi[0], "\n你要做的：无需操作（主窗口修复 foreman 后，下次启动自检通过会自动恢复派发）") ||
		!strings.Contains(fyi[0], "项目 p") {
		t.Fatalf("owner FYI = %q", fyi)
	}
	r.h = r.build() // restart: the same failure again
	r.tick()
	r.head = "dddddddddddd" // and a new head, still failing the same way
	r.tick()
	if n := len(r.rows(`SELECT text FROM main_notes`)) + len(r.rows(`SELECT message FROM notify_queue WHERE kind = 'outcome_preflight'`)); n != 2 {
		t.Errorf("the same failure was reported again: %d rows", n)
	}
	r.verdict = stagecheck.Health{OK: true}
	r.h = r.build()
	r.tick()
	if !r.h.Open() {
		t.Error("gate stayed closed after a passing preflight")
	}
	r.verdict = probeFailure() // a new failure after recovery is reported again
	r.head = "eeeeeeeeeeee"
	r.ver = "v2" // a new foreman: the healthy project is checked on start (D-411)
	r.h = r.build()
	r.tick()
	if got := len(r.rows(`SELECT text FROM main_notes`)); got != 2 {
		t.Errorf("%d notes after a second failure, want 2", got)
	}
}

// test:preflight-status-line (D-384): every project has a preflight line in
// foreman status: never checked, passed, failed.
func TestPreflightStatusLine(t *testing.T) {
	t.Parallel()
	r := newPreflightRig(t)
	if got := strings.Join(r.h.PreflightLines(), "\n"); !strings.Contains(got, "项目 p 开工前自检：尚未进行") {
		t.Errorf("never checked: %q", got)
	}
	r.tick()
	if got := strings.Join(r.h.PreflightLines(), "\n"); !strings.Contains(got, "项目 p 开工前自检：通过（aaaaaaa") {
		t.Errorf("passed: %q", got)
	}
	r.verdict = probeFailure()
	r.head, r.tool = "bbbbbbbbbbbb", "t2" // the toolchain moved
	r.tick()
	got := strings.Join(r.h.PreflightLines(), "\n")
	if !strings.Contains(got, "项目 p 开工前自检：未通过（bbbbbbb") || !strings.Contains(got, "mise exec -- node --version") || !strings.Contains(got, "暂停派发") {
		t.Errorf("failed: %q", got)
	}
}

// test:toolchain-probe-argvs (D-384): the tool probes are derived from the
// tools mise.toml declares (and .tool-versions), backend-prefixed names are
// skipped, and a project without them has none.
func TestToolchainProbeArgvs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got := stagecheck.ProbeArgvs(dir); got != nil {
		t.Fatalf("empty checkout: %v", got)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lines := func() (got []string) {
		for _, a := range stagecheck.ProbeArgvs(dir) {
			got = append(got, strings.Join(a, " "))
		}
		return got
	}
	write("mise.toml", "[tools]\nnode = \"22\"\ngo = { version = \"1.27\" }\n\"npm:tsx\" = \"latest\"\ngitleaks = \"8\"\nrust = \"stable\"\nzig = \"0.14\"\n\n[env]\nFOO = \"1\"\n")
	want := []string{"mise exec -- gitleaks version", "mise exec -- go version", "mise exec -- node --version", "mise exec -- rustc --version", "mise exec -- zig version"}
	if got := lines(); !slices.Equal(got, want) {
		t.Errorf("probes %q, want %q", got, want)
	}
	if err := os.Remove(filepath.Join(dir, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	write(".tool-versions", "nodejs 22.1.0\npython 3.12 3.11\n# c\n")
	if got, want := lines(), []string{"mise exec -- node --version", "mise exec -- python --version"}; !slices.Equal(got, want) {
		t.Errorf(".tool-versions probes %q, want %q", got, want)
	}
}

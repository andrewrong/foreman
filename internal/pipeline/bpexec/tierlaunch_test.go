package bpexec

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// What the stub's session does when the executor asks for it.
const (
	notLaunched = iota // held back: no process
	lockOnly           // the process started, its pid is not read yet
	alive              // running with a recorded pid
	badResult          // ran and returned a bad result
)

// tierRig drives Exec.Tick on one large requirement; its Host stands in for
// the session stages.
type tierRig struct {
	Host
	t       *testing.T
	ctx     context.Context
	st      *sqlite.Stores
	e       *Exec
	dir     string
	tier    string
	slot    bool
	coder   string // role.coder.model
	session int
	ran     []string // "model/tier" of every run row Exec was asked to run
	started []string // the tiers recorded as session starts
}

func (*tierRig) Serves(string) bool                              { return true }
func (r *tierRig) Acquire(context.Context, string) (bool, error) { return r.slot, nil }
func (*tierRig) Release(context.Context, string) error           { return nil }
func (*tierRig) Finished(string, string) error                   { return nil }
func (r *tierRig) Dir(run string) string                         { return filepath.Join(r.dir, run) }
func (r *tierRig) Launched(run string) bool {
	_, err := os.Stat(filepath.Join(r.Dir(run), recover.LockFileName))
	return err == nil
}
func (r *tierRig) Model(role string) string {
	return map[string]string{"coder": r.coder, "reviewer": "opus"}[role]
}

func (r *tierRig) Exec(_ context.Context, _, run, _ string) (*model.Event, error) {
	r.ran = append(r.ran, r.row(run))
	if r.session == notLaunched {
		return nil, nil
	}
	testkit.WriteFile(r.t, filepath.Join(r.Dir(run), recover.LockFileName), "{}")
	if r.session == lockOnly {
		return nil, nil
	}
	r.sql(`UPDATE runs SET status = 'running', pid = 1, pid_start = '1' WHERE id = '` + run + `'`)
	if r.session == badResult {
		return &model.Event{Name: model.EventBadResult, Detail: "no result"}, nil
	}
	return nil, nil
}

func newTierRig(t *testing.T) *tierRig {
	t.Helper()
	r := &tierRig{t: t, ctx: context.Background(), dir: t.TempDir(), tier: "normal", slot: true, coder: "sonnet"}
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	st, err := sqlite.Open(r.ctx, filepath.Join(r.dir, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	r.st = st
	seedReq(t, r.ctx, st)
	r.sql(`UPDATE requirements SET spec = json_set(spec, '$.sizing', json('{"est_lines": 500}')) WHERE id = 'R-1'`)
	r.e = &Exec{DB: st.Work, Clock: clk, Host: r, Life: &bpapply.Blueprint{DB: st.Work, Clock: clk},
		Tier:        func(context.Context, *sql.Tx) (string, error) { return r.tier, nil },
		TierStarted: func(_ context.Context, _ *sql.Tx, tier string) error { r.started = append(r.started, tier); return nil }}
	return r
}

func (r *tierRig) sql(q string) {
	r.t.Helper()
	if err := r.st.Work.Write(r.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.ctx, q)
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *tierRig) row(run string) (got string) {
	r.t.Helper()
	if err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT model || '/' || tier FROM runs WHERE id = ?`, run).Scan(&got)
	}); err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *tierRig) machine() (m blueprint.Machine) {
	r.t.Helper()
	if err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) (err error) {
		m, err = fx.Load(r.ctx, tx, "R-1")
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
	return m
}

func (r *tierRig) tick() {
	r.t.Helper()
	if _, err := r.e.Tick(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

// coding ticks until the coder slot was asked for: drafted, queued, dispatch.
func (r *tierRig) dispatch() {
	r.t.Helper()
	r.tick()
	r.tick()
}

// launch ticks until a session is asked for, with a session doing what and checks what it was launched
// with and the requirement's cap, in multiples of the cap before any session.
func (r *tierRig) launch(what int, want string, caps float64) {
	r.t.Helper()
	r.session = what
	n := len(r.ran)
	for i := 0; i < 3 && len(r.ran) == n; i++ {
		r.tick() // a retry may dispatch again first
	}
	if len(r.ran) != n+1 || r.ran[n] != want {
		r.t.Fatalf("launched %v in state %s, want %s", r.ran[n:], r.machine().State, want)
	}
	if got, base := r.machine().CostCap, blueprint.BudgetOf(500).CostUSD; got != caps*base {
		r.t.Errorf("cap %v after %s, want %v x %v", got, want, caps, base)
	}
}

// test:tier-cap-follows-the-launched-session (D-651): model, tier and cap are
// decided when the session is really started, not when the slot is asked for.
func TestTierCapFollowsTheLaunchedSession(t *testing.T) {
	t.Run("waited for a slot while the tier fell", func(t *testing.T) {
		r := newTierRig(t)
		r.tier, r.slot = tierHigh, false
		r.dispatch()
		if st := r.machine(); st.State != blueprint.Waiting || st.CostCap != blueprint.BudgetOf(500).CostUSD {
			t.Fatalf("state %s cap %v, want waiting with the normal cap", st.State, st.CostCap)
		}
		r.tier, r.slot = "normal", true
		r.tick() // lease granted
		r.launch(alive, "sonnet/normal", 1)
	})
	t.Run("tier fell between dispatch and launch", func(t *testing.T) {
		r := newTierRig(t)
		r.tier = tierHigh
		r.dispatch()
		r.tier = "normal"
		r.launch(alive, "sonnet/normal", 1)
	})
	t.Run("tier rose between dispatch and launch", func(t *testing.T) {
		r := newTierRig(t)
		r.dispatch()
		r.tier = tierHigh
		r.launch(notLaunched, "opus/high", 1)
		r.launch(alive, "opus/high", 2)
		r.launch(alive, "opus/high", 2) // never twice
	})
}

// test:tier-retry-keeps-the-session-model (D-651): a retry of the same coder
// session keeps what it started with, whatever the tier does since, so no
// transcript of another model that misses later work is ever resumed.
func TestTierRetryKeepsTheSessionModel(t *testing.T) {
	for name, c := range map[string]struct {
		first, then, want string
		caps              float64
	}{
		"rose": {"normal", tierHigh, "sonnet/normal", 1},
		"fell": {tierHigh, "normal", "opus/high", 2},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTierRig(t)
			r.tier = c.first
			r.dispatch()
			r.launch(badResult, c.want, c.caps)
			r.tier = c.then
			r.launch(badResult, c.want, c.caps)
		})
	}
}

// test:tier-session-start-recorded-once (D-651): the tier is recorded for the
// hysteresis when a session's process started, once, and by nothing else.
func TestTierSessionStartRecordedOnce(t *testing.T) {
	r := newTierRig(t)
	r.tier = tierHigh
	r.dispatch()
	r.launch(notLaunched, "opus/high", 1)
	if len(r.started) != 0 {
		t.Fatalf("recorded %v with no process started", r.started)
	}
	r.launch(alive, "opus/high", 2)
	r.launch(alive, "opus/high", 2)
	if len(r.started) != 1 || r.started[0] != tierHigh {
		t.Errorf("recorded %v, want one high start", r.started)
	}
}

// test:tier-leaves-a-launched-run-alone (D-651): a run whose process started but
// whose pid is not read yet is not re-tiered.
func TestTierLeavesALaunchedRunAlone(t *testing.T) {
	r := newTierRig(t)
	r.dispatch()
	r.launch(lockOnly, "sonnet/normal", 1)
	r.tier = tierHigh
	r.launch(alive, "sonnet/normal", 1)
}

// paused is what a quota or volume pause, and a row from before the upgrade,
// look like: pending, no launch lock, the old pid still there.
func (r *tierRig) paused() {
	r.t.Helper()
	runs, err := filepath.Glob(filepath.Join(r.dir, "*", recover.LockFileName))
	if err != nil {
		r.t.Fatal(err)
	}
	for _, f := range runs {
		if err := os.Remove(f); err != nil {
			r.t.Fatal(err)
		}
	}
	r.sql(`UPDATE runs SET status = 'pending', pid = 1, pid_start = '1' WHERE status IN ('pending', 'running')`)
}

// test:tier-leaves-a-launched-run-alone (D-651): an old pid on a pending run
// without a launch lock is no started process.
func TestTierIgnoresAStalePid(t *testing.T) {
	t.Run("coder", func(t *testing.T) {
		r := newTierRig(t)
		r.dispatch()
		r.launch(notLaunched, "sonnet/normal", 1)
		r.paused()
		r.tier = tierHigh
		r.launch(notLaunched, "opus/high", 1)
		if m := r.machine(); m.Started.Session != "" || len(r.started) != 0 {
			t.Errorf("recorded %+v %v with no process started", m.Started, r.started)
		}
	})
	t.Run("reviewer restart", func(t *testing.T) {
		r := newTierRig(t)
		r.dispatch()
		for _, name := range []string{"coder_ok", "check_pass"} {
			if _, err := r.e.Life.Apply(r.ctx, "R-1", blueprint.Event{Name: name}); err != nil {
				t.Fatal(err)
			}
		}
		r.launch(alive, "opus/normal", 1)
		r.paused()
		r.tier = tierHigh
		r.launch(alive, "opus/high", 1)
		if len(r.started) != 2 || r.started[1] != tierHigh {
			t.Errorf("recorded %v, want the restart in high too", r.started)
		}
	})
}

// test:tier-retry-keeps-the-session-model (D-651): below the large estimate the
// high tier runs the configured coder model, never a lower one.
func TestTierHighKeepsTheConfiguredCoderModel(t *testing.T) {
	for _, configured := range []string{"opus", "haiku"} {
		r := newTierRig(t)
		r.coder, r.tier = configured, tierHigh
		r.sql(`UPDATE requirements SET spec = json_set(spec, '$.sizing', json('{"est_lines": 100}')) WHERE id = 'R-1'`)
		r.dispatch()
		r.session = notLaunched
		r.tick()
		if len(r.ran) != 1 || r.ran[0] != configured+"/high" {
			t.Errorf("launched %v, want %s/high", r.ran, configured)
		}
	}
}

package sched

// The invariants of the random state-machine test, and the snapshot they
// compare. They look only at work.db and at what the scripted world shows.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/smcheck"
)

type smRun struct{ id, role, status, step, req string }

type smStep struct {
	typ, state, stage, reason string
	deadline                  string
	counters                  map[string]int
}

type smSnap struct {
	steps map[string]smStep
	reqs  map[string]string // id -> status/hold
	runs  []smRun
	asks  map[string]string // id -> status
	askOf map[string]string // id -> requirement
}

func (st smStep) config() string {
	if st.state == "done" || st.state == "dropped" {
		return st.state // a terminal step keeps its last stage and reason, which mean nothing
	}
	return st.state + "/" + st.stage + "/" + st.reason
}

// each runs a query and hands every row to fn.
func each(tx *sql.Tx, query string, fn func(sc *sql.Rows) error) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (w *smWorld) snap() (smSnap, error) {
	sn := smSnap{steps: map[string]smStep{}, reqs: map[string]string{}, asks: map[string]string{}, askOf: map[string]string{}}
	err := w.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return errors.Join(
			each(tx, `SELECT id, type, state, COALESCE(stage, ''), COALESCE(reason, ''), COALESCE(deadline, ''), counters FROM steps ORDER BY id`,
				func(sc *sql.Rows) error {
					var id, counters string
					var st smStep
					if err := sc.Scan(&id, &st.typ, &st.state, &st.stage, &st.reason, &st.deadline, &counters); err != nil {
						return err
					}
					if err := json.Unmarshal([]byte(counters), &st.counters); err != nil {
						return err
					}
					sn.steps[id] = st
					return nil
				}),
			each(tx, `SELECT id, status || '/' || hold FROM requirements ORDER BY id`, func(sc *sql.Rows) error {
				var id, v string
				err := sc.Scan(&id, &v)
				sn.reqs[id] = v
				return err
			}),
			each(tx, `SELECT id, role, status, COALESCE(step_id, ''), req_id FROM runs ORDER BY id`, func(sc *sql.Rows) error {
				var r smRun
				err := sc.Scan(&r.id, &r.role, &r.status, &r.step, &r.req)
				sn.runs = append(sn.runs, r)
				return err
			}),
			each(tx, `SELECT id, status, req_id FROM asks ORDER BY id`, func(sc *sql.Rows) error {
				var id, v, req string
				err := sc.Scan(&id, &v, &req)
				sn.asks[id], sn.askOf[id] = v, req
				return err
			}))
	})
	return sn, err
}

// smTolerateKilling gates out BUG-KILL (D-163): kill_run and kill_runs only mark
// a Run killing, and nothing but recover.Startup finishes the kill, so the
// session keeps running, its lease stays held and a drain never completes
// until the daemon restarts. TestKilledRunIsReclaimedWithoutRestart is the
// skipped reproduction; the random test restarts the daemon when it settles.
const smTolerateKilling = true

// smTolerateDenyLoop gates out BUG-DENY (D-163): the owner's deny of a guardrail
// ask (H22) sends the integrate step back to merge, where the same guardrail
// hits again and asks again, and every deny counts access_denied past its cap
// of 1 (C-02: a loop needs a bound). The random test never answers deny.
const smTolerateDenyLoop = true

// The configuration a step must be in while a Run of the role is live.
func smRunConfig(role string) (string, bool) {
	c, ok := map[string]string{"coder": "running/code/", "reviewer": "running/review/", "check": "running/check/",
		"ci_watch": "waiting/check/ci", "merge": "running/merge/"}[role]
	return c, ok
}

// smSessionRole: the roles whose Runs are model sessions, backed by a process.
func smSessionRole(role string) bool {
	return slices.Contains([]string{"coder", "reviewer", "planner", "rescuer"}, role)
}

// smSpec is the state machine as the spec checker reads it; the configurations
// and counter caps are what invariant 6 holds the database to.
func smSpec() (*smcheck.Spec, error) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "design", "state-machine.yaml"))
	if err != nil {
		return nil, err
	}
	return smcheck.Parse(raw)
}

// checkSnap is invariants 1, 3 (the drain is completable) and 6 on one
// snapshot. afterTick says a Tick has just finished, which is when a Run may
// no longer wait for a Tick to notice that its process ended.
func (w *smWorld) checkSnap(sn smSnap, spec *smcheck.Spec, afterTick bool) []string {
	var bad []string
	add := func(format string, args ...any) { bad = append(bad, fmt.Sprintf(format, args...)) }
	for _, r := range sn.runs {
		st, hasStep := sn.steps[r.step]
		live := r.status == "pending" || r.status == "running"
		// 1: a live Run belongs to a step that is in the state that drives it.
		if want, ok := smRunConfig(r.role); ok && live && (!hasStep || st.config() != want) {
			add("I1: %s Run %s is %s but its step %s is %s, want %s", r.role, r.id, r.status, r.step, st.config(), want)
		}
		if r.status == "running" && afterTick && smSessionRole(r.role) {
			// A first handler error leaves the Run to be tried again (S91): that is counted, not an orphan.
			if p := w.procs[filepath.Join(w.home, "runs", r.id)]; (p == nil || !p.alive) && st.counters["tick_errors"] == 0 {
				add("I1: %s Run %s is running with no live process after a Tick", r.role, r.id)
			}
		}
		if r.status == "killing" && afterTick && !smTolerateKilling {
			add("I1: Run %s (%s) is still killing after a Tick: its process is not reclaimed until a restart", r.id, r.role)
		}
		// 3: a drain is over once the sessions are; no other Run may hold it up.
		if r.status == "running" && afterTick && w.halted() && !smSessionRole(r.role) {
			add("I3: %s Run %s is running while the daemon drains and no process backs it, so the drain cannot complete", r.role, r.id)
		}
	}
	if afterTick {
		bad = append(bad, w.checkLeases(sn)...)
	}
	bad = append(bad, w.checkConfigs(sn, spec)...)
	return bad
}

// checkLeases is invariant 7: a lease the scheduler holds belongs to a live Run
// (kept under its step id, or its run id for a planner or rescuer), and no Run
// holds two. A lease of anything else keeps a session slot or the merge slot
// from every other requirement until the next restart. The lease of a Run that
// was killed (a kill marks the Run and nothing settles its lease) is BUG-KILL's
// and tolerated; the restart that settle does clears it.
func (w *smWorld) checkLeases(sn smSnap) []string {
	var bad []string
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	owners := map[string][]string{}
	for key := range w.s.leases {
		found := false
		for _, r := range sn.runs {
			live := r.status == "pending" || r.status == "running" || (smTolerateKilling && (r.status == "killing" || r.status == "killed"))
			if live && (r.id == key || (r.step == key && r.role != "rescuer")) { // a rescuer's lease is kept under its run id
				owners[r.id] = append(owners[r.id], key)
				found = true
			}
		}
		if !found {
			bad = append(bad, fmt.Sprintf("I7: lease %s belongs to no live Run", key))
		}
	}
	for run, keys := range owners {
		if len(keys) > 1 {
			bad = append(bad, fmt.Sprintf("I7: Run %s holds %d leases (%v): one is leaked until a restart", run, len(keys), keys))
		}
	}
	return bad
}

// checkConfigs is invariant 6: every step is in a configuration the checked
// state machine has, and every counter stays within its cap.
func (w *smWorld) checkConfigs(sn smSnap, spec *smcheck.Spec) []string {
	var bad []string
	ids := make([]string, 0, len(sn.steps))
	for id := range sn.steps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		st := sn.steps[id]
		if !slices.Contains(spec.Terminal, st.state) {
			cf := smcheck.Config{State: st.state, Stage: st.stage, Type: st.typ, Reason: st.reason}
			if !slices.Contains(spec.Configs, cf) {
				bad = append(bad, fmt.Sprintf("I6: step %s is in %s, which is not a configuration of the state machine", id, cf))
			}
		}
		// C-02: a timed wait has its deadline (state-machine.yaml dims.waiting_reasons).
		if st.state == "waiting" && slices.Contains([]string{"quota", "infra", "access", "rescue", "ci"}, st.reason) && st.deadline == "" {
			bad = append(bad, fmt.Sprintf("I6: step %s waits for %s with no deadline", id, st.reason))
		}
		for _, c := range spec.Counters {
			if n := st.counters[c.Name]; n > c.Cap {
				bad = append(bad, fmt.Sprintf("I6: step %s counter %s = %d exceeds its cap %d", id, c.Name, n, c.Cap))
			}
		}
	}
	return bad
}

// checkApplied is invariants 4 and 5 over what one action did. before is the
// snapshot before it; applied are the Transitions the scheduler reported.
func (w *smWorld) checkApplied(before, after smSnap, applied []smApplied, action string) []string {
	var bad []string
	cur := map[string]smStep{}
	for id, st := range before.steps {
		cur[id] = st
	}
	explained := map[string]bool{}
	for _, a := range applied {
		b, known := cur[a.step]
		if a.out.Ignored {
			continue
		}
		explained[a.step] = true
		next := b
		next.state, next.stage, next.reason = a.out.To.State, a.out.To.Stage, a.out.To.Reason
		if next.state == "done" || next.state == "dropped" {
			next.stage, next.reason = b.stage, b.reason
		}
		cur[a.step] = next
		bad = append(bad, w.checkCause(a, b, known)...)
	}
	holdMoved := map[string]bool{}
	for id, v := range after.reqs {
		if before.reqs[id] != v {
			holdMoved[id] = true
		}
	}
	for id, st := range after.steps {
		b, known := before.steps[id]
		if !known || b.config() == st.config() {
			continue // a step created by the inbox, the derivation or an effect (add_fix_step) is no state change
		}
		req := id[:strings.Index(id, "/")]
		// 4: only Transition changes state; a change is either one it reported or
		// the fan-out of a requirement transition (HOLD-1, owner answers).
		if !explained[id] && !holdMoved[req] {
			bad = append(bad, fmt.Sprintf("I4: step %s moved %s -> %s in %q without a Transition", id, b.config(), st.config(), action))
		}
		// 5: an owner answer lifts the hold and resumes the step where the hold was
		// set (an acknowledged privguard refusal is re-checked, not coded again).
		if action == "answer" && b.state == "waiting" && b.reason == "hold" && st.state == "queued" && st.stage != b.stage {
			bad = append(bad, fmt.Sprintf("I5: the owner's answer resumed %s at %s, the hold was set at %s", id, st.stage, b.stage))
		}
		if last, ok := cur[id]; explained[id] && ok && last.config() != st.config() && !holdMoved[req] {
			bad = append(bad, fmt.Sprintf("I4: step %s is %s but the last Transition said %s", id, st.config(), last.config()))
		}
	}
	return bad
}

// checkCause is invariant 5: no model session is dispatched because of what is
// not the code. A step goes back to the coder only for a failure of the code
// (a new L0 failure, a review verdict, a merge-back conflict, a rescue); a hold
// the owner lifted resumes where it was set, so an acknowledged privguard
// refusal is re-checked first and is not handed to the coder.
func (w *smWorld) checkCause(a smApplied, before smStep, known bool) []string {
	var bad []string
	if !known {
		return nil
	}
	cause := causeOf(a.ev.Detail, a.ev.LogTail)
	toCode := a.out.To.State == "queued" && a.out.To.Stage == "code" && before.stage != "code"
	switch {
	case a.ev.Name == "needs_action" && (a.out.To.State != "waiting" || a.out.To.Reason != "hold"):
		bad = append(bad, fmt.Sprintf("I5: needs_action on %s went to %s/%s/%s, want an owner hold at once (D-151)", a.step, a.out.To.State, a.out.To.Stage, a.out.To.Reason))
	case a.ev.Name == "tick_error" && !(a.out.To.State == before.state && a.out.To.Stage == before.stage && a.out.To.Reason == before.reason) &&
		!(a.out.To.State == "waiting" && (a.out.To.Reason == "infra" || a.out.To.Reason == "hold")):
		bad = append(bad, fmt.Sprintf("I5: tick_error on %s went to %s/%s/%s, want to stay, back off or hold (D-151)", a.step, a.out.To.State, a.out.To.Stage, a.out.To.Reason))
	case toCode && !slices.Contains([]string{"check_fail", "review_changes", "merge_back_conflict", "rescue_decision"}, a.ev.Name):
		bad = append(bad, fmt.Sprintf("I5: %s sent step %s back to the coder (row %s) though it is not a code failure", a.ev.Name, a.step, a.out.RowID))
	case toCode && a.ev.Name == "check_fail" && a.out.RowID != "S50":
		bad = append(bad, fmt.Sprintf("I5: check_fail (%s) of %s went to the coder through row %s, want S50", cause, a.step, a.out.RowID))
	case a.ev.Name == "hold_released" && a.out.To.State == "queued" && a.out.To.Stage != before.stage:
		bad = append(bad, fmt.Sprintf("I5: hold release of %s resumed at %s, the hold was set at %s", a.step, a.out.To.Stage, before.stage))
	case slices.Contains([]string{"infra", "config", "push"}, cause) && toCode:
		bad = append(bad, fmt.Sprintf("I5: an event caused by %s dispatched the coder for %s", cause, a.step))
	}
	return bad
}

// openAsks lists the open asks with their option ids, in id order.
func (w *smWorld) openAsks() (ids, reqs []string, opts [][]string, err error) {
	err = w.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id, req_id, options FROM asks WHERE status = 'open' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, req, raw string
			if err := rows.Scan(&id, &req, &raw); err != nil {
				return err
			}
			var os []struct{ ID string }
			if err := json.Unmarshal([]byte(raw), &os); err != nil {
				return err
			}
			var o []string
			for _, x := range os {
				o = append(o, x.ID)
			}
			ids, reqs, opts = append(ids, id), append(reqs, req), append(opts, o)
		}
		return rows.Err()
	})
	return
}

// holdsLease: the scheduler still holds a lease for the Run.
func (w *smWorld) holdsLease(r smRun) bool {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	return w.s.leases[r.id] != nil || (r.step != "" && w.s.leases[r.step] != nil)
}

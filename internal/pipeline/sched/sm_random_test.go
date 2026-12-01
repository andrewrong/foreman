package sched

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/smcheck"
)

// test:state-machine-random-sequences (D-163): random sequences of what can
// happen to the pipeline (requirements submitted, sessions ending well, badly,
// silently or by timeout, checks passing or failing, handler errors, refused
// pushes, a daemon restart, a deploy drain, the owner answering, the clock
// moving) are run through the real Scheduler, Engine and sqlite. After every
// action the invariants of sm_check_test.go must hold, and at the end of every
// sequence the pipeline must settle: with the faults removed, every requirement
// is done, dropped or parked on the owner within a bounded number of Ticks.
//
// A failing sequence is shrunk by rapid and printed as the list of actions
// ("Action ..." lines with their draws). Deeper runs:
//
//	go test ./internal/pipeline/sched -run TestStateMachineRandomSequences -rapid.checks=2000
//
// Under -race (CI) the default is smRaceChecks sequences instead of rapid's
// 100, because the detector makes each sequence ~20x slower and the package
// must stay inside the test time budget; an explicit -rapid.checks wins, and
// the invariants are the same. -rapid.seed=N replays a run; -rapid.failfile replays a saved failure file.
func TestStateMachineRandomSequences(t *testing.T) {
	limitChecksUnderRace()
	spec, err := smSpec()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	defer func() {
		var keys []string
		for k, n := range seen {
			keys = append(keys, fmt.Sprintf("%s=%d", k, n))
		}
		sort.Strings(keys)
		t.Logf("configurations reached (type/state/stage/reason, req hold):\n  %s", strings.Join(keys, "\n  "))
	}()
	rapid.Check(t, func(rt *rapid.T) {
		w, err := newSMWorld(rt.Logf)
		if err != nil {
			rt.Fatalf("world: %v", err)
		}
		defer w.close()
		m := &smMachine{w: w, spec: spec, seen: seen}
		rt.Repeat(m.actions())
		m.settle(rt)
	})
}

// smRaceChecks is the default number of random sequences under -race.
const smRaceChecks = "10"

// limitChecksUnderRace lowers rapid's default check count in a race build
// unless -rapid.checks was given on the command line.
func limitChecksUnderRace() {
	if !smRaceBuild {
		return
	}
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "rapid.checks" })
	if !given {
		if err := flag.Set("rapid.checks", smRaceChecks); err != nil {
			panic(err)
		}
	}
}

type smMachine struct {
	w    *smWorld
	spec *smcheck.Spec
	seen map[string]int // configurations reached over all sequences, for the log
}

func (m *smMachine) must(rt *rapid.T, sn smSnap, err error) smSnap {
	if err != nil {
		rt.Fatalf("snapshot: %v", err)
	}
	return sn
}

// act wraps an action with the snapshots and invariant checks around it.
func (m *smMachine) act(name string, ticks bool, f func(rt *rapid.T)) func(*rapid.T) {
	return func(rt *rapid.T) {
		w := m.w
		before, err := w.snap()
		before = m.must(rt, before, err)
		napplied, nproblems := len(w.applied), len(w.problems)
		f(rt)
		after, err := w.snap()
		after = m.must(rt, after, err)
		for _, st := range after.steps {
			m.seen[st.typ+"/"+st.config()]++
		}
		for _, v := range after.reqs {
			m.seen["req "+v]++
		}
		for _, a := range w.applied[napplied:] {
			if !a.out.Ignored {
				m.seen["row "+a.out.RowID]++
			}
		}
		bad := w.checkSnap(after, m.spec, ticks)
		bad = append(bad, w.checkApplied(before, after, w.applied[napplied:], name)...)
		bad = append(bad, w.problems[nproblems:]...)
		if len(bad) > 0 {
			rt.Fatalf("after %s:\n  %s\n%s", name, strings.Join(bad, "\n  "), m.describe(after))
		}
	}
}

func (m *smMachine) tick(rt *rapid.T) {
	w := m.w
	progressed, err := w.s.Tick(context.Background())
	rt.Logf("tick: progressed=%v err=%v", progressed, err)
	if err != nil && !strings.Contains(err.Error(), "[cause=") {
		rt.Fatalf("I0: a Tick failed for a reason no action injected: %v", err)
	}
}

func (m *smMachine) actions() map[string]func(*rapid.T) {
	w := m.w
	ctx := context.Background()
	return map[string]func(*rapid.T){
		"submit": m.act("submit", false, func(rt *rapid.T) {
			if w.nextReq >= 3 {
				rt.Skip()
			}
			id, err := w.submit()
			if err != nil {
				rt.Fatalf("submit: %v", err)
			}
			rt.Logf("submitted %s", id)
		}),
		"tick": m.act("tick", true, m.tick),
		"tick-burst": m.act("tick-burst", true, func(rt *rapid.T) {
			for i := 0; i < 3; i++ {
				m.tick(rt)
				w.clk.Advance(time.Minute)
			}
		}),
		"session-ends": m.act("session-ends", false, m.sessionEnds),
		"progress":     m.act("progress", true, m.progress(false)),
		"progress2":    m.act("progress", true, m.progress(false)),
		"progress3":    m.act("progress", true, m.progress(true)),
		"inject-check": m.act("inject-check", false, func(rt *rapid.T) {
			w.push("check", smCheckShot(rt))
		}),
		"inject-integrate": m.act("inject-integrate", false, func(rt *rapid.T) {
			w.push("integrate", smIntegrateShot(rt))
		}),
		"inject-merge": m.act("inject-merge", false, func(rt *rapid.T) {
			w.push("merge", smMergeShot(rt))
		}),
		"restart": m.act("restart", false, func(rt *rapid.T) {
			if err := w.restart(); err != nil {
				rt.Fatalf("restart: %v", err)
			}
			rt.Logf("daemon restarted")
		}),
		"drain-begin": m.act("drain-begin", false, func(rt *rapid.T) {
			ttl := rapid.SampledFrom([]time.Duration{10 * time.Minute, 2 * time.Hour}).Draw(rt, "ttl")
			w.drainUntil = w.clk.Now().Add(ttl)
		}),
		"drain-end": m.act("drain-end", false, func(rt *rapid.T) { w.drainUntil = time.Time{} }),
		"answer": m.act("answer", false, func(rt *rapid.T) {
			ids, reqs, opts, err := w.openAsks()
			if err != nil || len(ids) == 0 {
				rt.Skip()
			}
			i := rapid.IntRange(0, len(ids)-1).Draw(rt, "ask")
			choices := opts[i]
			if smTolerateDenyLoop { // BUG-DENY: see TestGuardrailDenyDoesNotLoop
				choices = slices.DeleteFunc(slices.Clone(choices), func(o string) bool { return o == "deny" })
			}
			opt := rapid.SampledFrom(choices).Draw(rt, "option")
			out, err := w.s.d.Engine.TransitionReq(ctx, w.stores.Work, reqs[i], state.Event{Name: "owner_answer", Answer: opt, AnswerOption: opt, AskID: ids[i],
				DropReason: "owner answered " + opt + " to " + ids[i]}) // as app.ownerAnswer
			rt.Logf("owner answers %s of %s with %s: row %s ignored=%v err=%v", ids[i], reqs[i], opt, out.RowID, out.Ignored, err)
			if err != nil {
				rt.Fatalf("I0: the owner's answer failed: %v", err)
			}
		}),
		"advance": m.act("advance", false, func(rt *rapid.T) {
			d := rapid.SampledFrom([]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute,
				31 * time.Minute, 61 * time.Minute, 5 * time.Hour, 25 * time.Hour}).Draw(rt, "by")
			w.clk.Advance(d)
		}),
	}
}

// sessionEnds ends the process of one live session in one of the ways a session
// ends. The scheduler learns of it at its next Tick.
func (m *smMachine) sessionEnds(rt *rapid.T) {
	dirs := m.w.liveDirs()
	if len(dirs) == 0 {
		rt.Skip()
	}
	dir := dirs[rapid.IntRange(0, len(dirs)-1).Draw(rt, "session")]
	m.endSession(rt, dir, true)
}

// progress ends every live session (well, or in a drawn way) and runs Ticks:
// the pipeline moves a whole stage in one action, so sequences get deep.
func (m *smMachine) progress(faulty bool) func(rt *rapid.T) {
	return func(rt *rapid.T) {
		for _, dir := range m.w.liveDirs() {
			m.endSession(rt, dir, faulty)
		}
		for i := 0; i < 2; i++ {
			m.tick(rt)
			m.w.clk.Advance(time.Minute)
		}
	}
}

func (m *smMachine) endSession(rt *rapid.T, dir string, draw bool) {
	w := m.w
	runID := filepath.Base(dir)
	sn, err := w.snap()
	sn = m.must(rt, sn, err)
	role := ""
	for _, r := range sn.runs {
		if r.id == runID {
			role = r.role
		}
	}
	way := "ok"
	if draw {
		ways := []string{"ok", "ok", "fail", "bad-result", "collect-error"}
		switch role {
		case "reviewer":
			ways = append(ways, "changes")
		case "rescuer":
			ways = []string{"ok", "drop", "replan", "fail"}
		case "planner":
			ways = []string{"fail", "collect-error"}
		}
		way = rapid.SampledFrom(ways).Draw(rt, "how")
	}
	w.procs[dir].alive = false
	head := "head-" + runID
	switch way {
	case "ok":
		name := map[string]string{"reviewer": model.EventReviewApprove, "rescuer": model.EventRescueDecision,
			"planner": model.EventPlannerFailed}[role]
		if name == "" {
			name = model.EventRunOK
		}
		w.finish[runID] = model.Event{Name: name, Head: head, Decision: "retry", Guidance: "try the other approach"}
	case "drop", "replan":
		w.finish[runID] = model.Event{Name: model.EventRescueDecision, Decision: way}
	case "changes":
		w.finish[runID] = model.Event{Name: model.EventReviewChanges, Head: head, Findings: []model.Finding{
			{Severity: "blocking", Path: "calc/calc.go", Line: 3, Problem: "Min returns the wrong value", CloseWhen: "Min(2, 3) is 2"}}, Detail: causeMark("code")}
	case "bad-result":
		w.finish[runID] = model.Event{Name: model.EventBadResult, Detail: "result.json is not valid " + causeMark("code")}
	case "collect-error":
		w.collectErr[runID] = errors.New("read result.json: input/output error " + causeMark("infra"))
	}
	rt.Logf("%s session %s ends: %s", role, runID, way)
}

func evShot(ev model.Event, cause string) smShot {
	ev.Detail = strings.TrimSpace(ev.Detail + " " + causeMark(cause))
	return smShot{ev: &ev, cause: cause}
}

func errShot(err error, cause string) smShot { return smShot{err: err, cause: cause} }

func smTransient(rt *rapid.T) error {
	msgs := []string{"dial tcp: connection reset by peer", "git: unable to create index.lock: file exists"}
	return errors.New(rapid.SampledFrom(msgs).Draw(rt, "error") + " " + causeMark("infra"))
}

func smNeedsAction(cause string) error {
	return model.NeedsAction("请处理环境问题 "+causeMark(cause), errors.New("environment problem "+causeMark(cause)))
}

func smRefusal(file string) string {
	r := &privguard.Refusal{Findings: []privguard.Finding{{Rule: "P2", Kind: "token", File: file, Line: 3}}}
	return r.Report("step")
}

func smFailing(rt *rapid.T) (name, tail string) {
	name = rapid.SampledFrom([]string{"TestMin", "TestMax"}).Draw(rt, "test")
	return name, fmt.Sprintf("--- FAIL: %s (0.00s)\n    calc_test.go:12: got 3, want 2", name)
}

func smCheckShot(rt *rapid.T) smShot {
	switch rapid.SampledFrom([]string{"pass", "fail", "privguard", "error", "needs-action", "infra"}).Draw(rt, "check") {
	case "fail":
		name, tail := smFailing(rt)
		return evShot(model.Event{Name: model.EventCheckFail, Head: "h-chk", FailingTests: []string{name}, LogTail: tail}, "code")
	case "privguard":
		file := rapid.SampledFrom([]string{"a.go", "b.go"}).Draw(rt, "file")
		return evShot(model.Event{Name: model.EventCheckFail, Head: "h-chk", FailingTests: []string{state.PrivacyCheck}, LogTail: smRefusal(file)}, "privguard")
	case "error":
		return errShot(smTransient(rt), "infra")
	case "needs-action":
		return errShot(smNeedsAction("config"), "config")
	case "infra":
		return evShot(model.Event{Name: model.EventInfra, Detail: "L0 sandbox failed to start"}, "infra")
	}
	return evShot(model.Event{Name: model.EventCheckPass, Head: "h-chk"}, "code")
}

func smIntegrateShot(rt *rapid.T) smShot {
	kinds := []string{"pass", "fail", "privguard", "ci-progress", "lease-wait", "deadline", "error", "needs-action",
		"push-nonff-ff", "push-nonff-diverged", "push-refused"}
	switch rapid.SampledFrom(kinds).Draw(rt, "integrate") {
	case "fail":
		name, tail := smFailing(rt)
		return evShot(model.Event{Name: model.EventL1Fail, PR: 7, Head: "pr-head", FailingTests: []string{name}, LogTail: tail}, "code")
	case "privguard":
		file := rapid.SampledFrom([]string{"a.go", "b.go"}).Draw(rt, "file")
		return evShot(model.Event{Name: model.EventL1Fail, PR: 7, Head: "pr-head", FailingTests: []string{state.PrivacyCheck}, LogTail: smRefusal(file)}, "privguard")
	case "ci-progress":
		return evShot(model.Event{Name: model.EventCIProgress, PR: 7}, "infra")
	case "lease-wait":
		return evShot(model.Event{Name: model.EventLeaseWait, PR: 7}, "infra")
	case "deadline":
		return evShot(model.Event{Name: model.EventDeadlinePassed, PR: 7, Detail: "GitHub has not seen the head"}, "infra")
	case "error":
		return errShot(smTransient(rt), "infra")
	case "needs-action":
		return errShot(smNeedsAction("config"), "config")
	case "push-nonff-ff":
		s := smShot{pushed: true, cause: "push", label: "refused push settled by a fast-forward"}
		return s
	case "push-nonff-diverged":
		return errShot(smNeedsAction("push"), "push")
	case "push-refused":
		return errShot(errors.New("integrate: push: ! [rejected] non-fast-forward "+causeMark("push")), "push")
	}
	return evShot(model.Event{Name: model.EventL1Pass, PR: 7, Head: "pr-head"}, "code")
}

func smMergeShot(rt *rapid.T) smShot {
	kinds := []string{"merged", "guardrail", "rereview", "conflict", "lease-wait", "ci-progress", "l1-fail", "error", "needs-action"}
	switch rapid.SampledFrom(kinds).Draw(rt, "merge") {
	case "guardrail":
		return evShot(model.Event{Name: model.EventGuardrailHit, Detail: "G-09 internal/workspace/x.go"}, "guardrail")
	case "rereview":
		return evShot(model.Event{Name: model.EventNeedsRereview, Head: "pr-head-2"}, "code")
	case "conflict":
		return evShot(model.Event{Name: model.EventMergeConflict, PR: 7}, "code")
	case "lease-wait":
		return evShot(model.Event{Name: model.EventLeaseWait, PR: 7}, "infra")
	case "ci-progress":
		return evShot(model.Event{Name: model.EventCIProgress, PR: 7}, "infra")
	case "l1-fail":
		name, tail := smFailing(rt)
		return evShot(model.Event{Name: model.EventL1Fail, PR: 7, Head: "pr-head", FailingTests: []string{name}, LogTail: tail}, "code")
	case "error":
		return errShot(smTransient(rt), "infra")
	case "needs-action":
		return errShot(smNeedsAction("config"), "config")
	}
	return evShot(model.Event{Name: model.EventMerged, PR: 7}, "code")
}

// settle is invariant 2: with every fault removed and the drain over, the
// pipeline reaches quiet within a bounded number of Ticks and clock steps, and
// quiet means every requirement is done, dropped or parked on the owner.
func (m *smMachine) settle(rt *rapid.T) {
	w := m.w
	w.script = map[string][]smShot{}
	w.collectErr = map[string]error{}
	if !w.drainUntil.IsZero() { // a drain ends at its deadline by itself
		if d := w.drainUntil.Sub(w.clk.Now()); d > 0 {
			w.clk.Advance(d + time.Second)
		}
		w.drainUntil = time.Time{}
	}
	const maxTicks = 400
	for i := 0; i < maxTicks; i++ {
		for _, dir := range w.liveDirs() {
			m.endSession(rt, dir, false)
		}
		if sn, err := w.snap(); err == nil && smTolerateKilling && slices.ContainsFunc(sn.runs, func(r smRun) bool { return r.status == "killing" || (r.status == "killed" && w.holdsLease(r)) }) {
			rt.Logf("settle: restart reclaims the Runs marked killing (BUG-KILL)")
			if err := w.restart(); err != nil {
				rt.Fatalf("restart: %v", err)
			}
		}
		np := len(w.problems)
		progressed, err := w.s.Tick(context.Background())
		if err != nil {
			rt.Fatalf("I2: Tick %d of the settle phase failed with every fault removed: %v", i, err)
		}
		if len(w.problems) > np {
			rt.Fatalf("settle: %s", strings.Join(w.problems[np:], "; "))
		}
		after, err := w.snap()
		after = m.must(rt, after, err)
		if bad := w.checkSnap(after, m.spec, true); len(bad) > 0 {
			rt.Fatalf("during settle:\n  %s", strings.Join(bad, "\n  "))
		}
		if !progressed && m.quiet(after) {
			return
		}
		switch {
		case i < 40:
			w.clk.Advance(time.Minute)
		case i < 100:
			w.clk.Advance(15 * time.Minute)
		default:
			w.clk.Advance(2 * time.Hour)
		}
	}
	sn, _ := w.snap()
	rt.Fatalf("I2: the pipeline did not settle in %d Ticks: %s", maxTicks, m.describe(sn))
}

// quiet: every requirement is finished or parked on the owner, and no Run lives.
func (m *smMachine) quiet(sn smSnap) bool { return m.stuck(sn) == "" }

// stuck names what keeps the pipeline from being quiet; empty when it is.
func (m *smMachine) stuck(sn smSnap) string {
	var out []string
	for id, v := range sn.reqs {
		status, hold, _ := strings.Cut(v, "/")
		if status != "submitted" || m.finished(sn, id) {
			continue
		}
		parked := hold == state.HoldParked
		if hold == state.HoldOwner || hold == state.HoldForeman {
			for ask, a := range sn.asks {
				parked = parked || (a == "open" && sn.askOf[ask] == id) // a hold with nothing asked about it is not parked
			}
		}
		if !parked {
			out = append(out, id+" is "+v)
		}
	}
	for _, r := range sn.runs {
		if r.status == "pending" || r.status == "running" || r.status == "killing" {
			if strings.HasPrefix(sn.reqs[r.req], "submitted/") {
				out = append(out, fmt.Sprintf("%s Run %s is %s", r.role, r.id, r.status))
			}
		}
	}
	return strings.Join(out, "; ")
}

// finished: the requirement has steps and every one is done or dropped.
func (m *smMachine) finished(sn smSnap, req string) bool {
	n := 0
	for id, st := range sn.steps {
		if reqOfStep(id) == req {
			n++
			if st.state != "done" && st.state != "dropped" {
				return false
			}
		}
	}
	return n > 0
}

func reqOfStep(step string) string { r, _, _ := strings.Cut(step, "/"); return r }

func (m *smMachine) describe(sn smSnap) string {
	var b strings.Builder
	for id, st := range sn.steps {
		fmt.Fprintf(&b, "\n  step %s %s %v", id, st.config(), st.counters)
	}
	for id, v := range sn.reqs {
		fmt.Fprintf(&b, "\n  req %s %s", id, v)
	}
	for _, r := range sn.runs {
		fmt.Fprintf(&b, "\n  run %s %s %s step %s", r.id, r.role, r.status, r.step)
	}
	return b.String() + "\n  stuck: " + m.stuck(sn)
}

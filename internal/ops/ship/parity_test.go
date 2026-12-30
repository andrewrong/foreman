package ship

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func (r *rig) branchFlags() map[string][2]bool {
	got := map[string][2]bool{}
	for _, b := range r.gates.input.Branches {
		got[b.Name] = [2]bool{b.NoDeadcode, b.NoAdvisor}
	}
	return got
}

// test:ship-per-branch-gate-skips (D-330): --no-deadcode and --no-advisor name a
// branch; the gates see the flag on that branch only, the global skip map stays
// empty, and --skip still works beside them.
func TestShipPerBranchGateSkips(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.taskBranch(t, "task/b", "b.txt", "b\n")
	r.NoDeadcode, r.NoAdvisor = []string{"task/a"}, []string{"task/a", "task/b"}
	r.Skip = []string{"size"}
	r.DryRun = true
	if code := r.run(t, "task/a", "task/b"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	got := r.branchFlags()
	if got["task/a"] != [2]bool{true, true} || got["task/b"] != [2]bool{false, true} {
		t.Errorf("per-branch flags = %v", got)
	}
	if len(r.gates.input.Skip) != 1 || !r.gates.input.Skip["size"] {
		t.Errorf("global skip = %v, want only size", r.gates.input.Skip)
	}
}

// test:ship-per-branch-skip-unknown (D-330): a branch that is not being shipped
// is a usage error (exit 2) before any gate runs or anything is merged.
func TestShipPerBranchSkipUnknown(t *testing.T) {
	for _, flag := range []string{"--no-deadcode", "--no-advisor"} {
		r := newRig(t)
		r.taskBranch(t, "task/a", "a.txt", "a\n")
		if flag == "--no-deadcode" {
			r.NoDeadcode = []string{"task/zzz"}
		} else {
			r.NoAdvisor = []string{"task/zzz"}
		}
		if code := r.run(t, "task/a"); code != 2 {
			t.Errorf("%s: exit %d, want 2:\n%s", flag, code, r.out)
		}
		if !strings.Contains(r.out.String(), flag+` "task/zzz" is not one of the branches being shipped`) {
			t.Errorf("%s: message:\n%s", flag, r.out)
		}
		if r.gates.fast != 0 || len(r.gates.redCalls) != 0 {
			t.Errorf("%s: gates ran for a refused ship", flag)
		}
	}
}

// ciFailRig is a rig whose CI fails twice (the rerun too) while the slow gate
// runs for five fake minutes.
func ciFailRig(t *testing.T) *rig {
	r := newRig(t)
	r.shipOne(t)
	r.ci.script = [][]Run{{r.fail(7, 1)}, {r.fail(7, 2)}}
	r.ci.logs = []string{"--- FAIL: TestBoom"}
	r.gates.clk, r.gates.slowWait = r.clk, 5*time.Minute
	t.Cleanup(drive(r.clk, 20*time.Second))
	return r
}

// test:ship-ci-fail-waits-for-slow-gate (D-330): a failed CI does not cancel the
// slow gates; the run waits for them and reports both the CI failure and the
// slow failure, exit 20.
func TestShipCiFailWaitsForSlowGate(t *testing.T) {
	r := ciFailRig(t)
	r.gates.slowErr = errString("new unreachable funcs: pkg.Foo")
	if code := r.run(t, "task/s"); code != 20 {
		t.Fatalf("exit %d, want 20:\n%s", code, r.out)
	}
	if !r.gates.slowDone || r.gates.slowCtxErr != nil {
		t.Errorf("slow gate was cut short: done=%v ctxErr=%v", r.gates.slowDone, r.gates.slowCtxErr)
	}
	out := r.out.String()
	for _, want := range []string{"--- FAIL: TestBoom", "CI failed: CI run 107 concluded failure", "slow gate failed: new unreachable funcs: pkg.Foo"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if rec := r.latest(t); rec.Exit != 20 || rec.Pushed != "" {
		t.Errorf("record = %+v", rec)
	}
}

// test:ship-ci-fail-slow-passes (D-330): a failed CI with a passing slow gate is
// still exit 20, and the slow gate ran to its end.
func TestShipCiFailSlowPasses(t *testing.T) {
	r := ciFailRig(t)
	if code := r.run(t, "task/s"); code != 20 {
		t.Fatalf("exit %d, want 20:\n%s", code, r.out)
	}
	if !r.gates.slowDone || r.gates.slowCtxErr != nil {
		t.Errorf("slow gate was cut short: done=%v ctxErr=%v", r.gates.slowDone, r.gates.slowCtxErr)
	}
	if strings.Contains(r.out.String(), "slow gate failed") {
		t.Errorf("a passing slow gate reported as failed:\n%s", r.out)
	}
}

// test:ship-ci-timeout-reports-slow-gate (D-330): a CI timeout also waits for the
// slow gate and lists its failure.
func TestShipCiTimeoutReportsSlowGate(t *testing.T) {
	r := newRig(t)
	r.shipOne(t)
	r.ci.script = [][]Run{{r.pending(7)}}
	r.gates.clk, r.gates.slowWait, r.gates.slowErr = r.clk, 40*time.Minute, errString("relevant tests failed")
	t.Cleanup(drive(r.clk, 20*time.Second))
	if code := r.run(t, "task/s"); code != 20 {
		t.Fatalf("exit %d, want 20:\n%s", code, r.out)
	}
	out := r.out.String()
	if !strings.Contains(out, "CI failed: "+errCITimeout.Error()) || !strings.Contains(out, "slow gate failed: relevant tests failed") || r.gates.slowCtxErr != nil {
		t.Errorf("ctxErr=%v output:\n%s", r.gates.slowCtxErr, out)
	}
}

// test:ship-ci-duration-line (D-330): the final CI verdict prints how long the
// run took, for a pass and for a failure; a run without times prints nothing.
func TestShipCiDurationLine(t *testing.T) {
	timed := func(run Run) Run {
		run.Started, run.Updated = run.Created, run.Created.Add(3*time.Minute+25*time.Second)
		return run
	}
	for name, tc := range map[string]struct {
		script func(r *rig) [][]Run
		want   string
	}{
		"pass":   {func(r *rig) [][]Run { return [][]Run{{timed(r.pass(7, 1))}} }, "CI 用时 3m25s"},
		"fail":   {func(r *rig) [][]Run { return [][]Run{{timed(r.fail(7, 1))}, {timed(r.fail(7, 2))}} }, "CI 用时 3m25s"},
		"notime": {func(r *rig) [][]Run { return [][]Run{{r.pass(7, 1)}} }, ""},
	} {
		r := newRig(t)
		r.shipOne(t)
		r.ci.script = tc.script(r)
		r.NoDeploy = true
		t.Cleanup(drive(r.clk, 20*time.Second))
		r.run(t, "task/s")
		out := r.out.String()
		if tc.want != "" && !strings.Contains(out, tc.want) {
			t.Errorf("%s: missing %q in:\n%s", name, tc.want, out)
		}
		if tc.want == "" && strings.Contains(out, "CI 用时") {
			t.Errorf("%s: duration printed without times:\n%s", name, out)
		}
	}
}

// sweepScript writes a stand-in for the owner's worktree sweeper: it prints its
// arguments and working directory as "removed" lines plus noise that must not
// reach the output.
func sweepScript(t *testing.T, exit string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sweep.sh")
	body := "#!/bin/sh\necho \"scanning...\"\necho \"removed $(pwd -P) ($*)\"\necho \"kept /x (dirty)\"\nexit " + exit + "\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// test:ship-cleanup-command (D-330): the configured sweep runs in the repo after
// a successful deploy, after the shipped branches are cleaned and before the
// "worktrees left" list; only its "removed" lines are shown.
func TestShipCleanupCommand(t *testing.T) {
	r := newRig(t)
	r.shipOne(t)
	r.CleanupCmd = []string{sweepScript(t, "0"), "--apply"}
	r.green(t)
	if code := r.run(t, "task/s"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	out := r.out.String()
	dir, _ := filepath.EvalSymlinks(r.work.Dir)
	want := "removed " + dir + " (--apply)"
	if !strings.Contains(out, want) || strings.Contains(out, "scanning") || strings.Contains(out, "kept /x") {
		t.Errorf("sweep output wrong, want %q only:\n%s", want, out)
	}
	if strings.Index(out, "branch deleted (task/s)") > strings.Index(out, want) {
		t.Errorf("sweep must run after the shipped branches are cleaned:\n%s", out)
	}
}

// test:ship-cleanup-paths (D-330): the sweep also runs after --no-deploy, never
// on a dry-run or a failed deploy, never when unconfigured, and a failing sweep
// is reported without changing the exit code.
func TestShipCleanupPaths(t *testing.T) {
	sweepOut := func(mut func(r *rig)) (string, int) {
		r := newRig(t)
		r.shipOne(t)
		r.CleanupCmd = []string{sweepScript(t, "0")}
		r.green(t)
		mut(r)
		code := r.run(t, "task/s")
		return r.out.String(), code
	}
	if out, code := sweepOut(func(r *rig) { r.NoDeploy = true }); code != 0 || !strings.Contains(out, "removed ") {
		t.Errorf("no-deploy: exit %d, sweep missing:\n%s", code, out)
	}
	if out, code := sweepOut(func(r *rig) { r.DryRun = true }); code != 0 || strings.Contains(out, "removed ") {
		t.Errorf("dry-run: exit %d, sweep ran:\n%s", code, out)
	}
	if out, code := sweepOut(func(r *rig) {
		r.dep.current = []Current{{SHA: "stale", Healthy: true}}
		r.dep.sha = nil
		r.VerifyTimeout = time.Minute
	}); code != 30 || strings.Contains(out, "removed ") {
		t.Errorf("failed deploy: exit %d, sweep ran:\n%s", code, out)
	}
	if out, code := sweepOut(func(r *rig) { r.CleanupCmd = nil; r.NoDeploy = true }); code != 0 || strings.Contains(out, "removed ") {
		t.Errorf("unconfigured: exit %d, sweep ran:\n%s", code, out)
	}
	out, code := sweepOut(func(r *rig) { r.CleanupCmd = []string{sweepScript(t, "3")}; r.NoDeploy = true })
	if code != 0 || !strings.Contains(out, "worktree sweep failed") {
		t.Errorf("failing sweep: exit %d:\n%s", code, out)
	}
}

// printed is the run's output that closes seen once it holds mark.
type printed struct {
	w    io.Writer
	mark string
	seen chan struct{}
	once sync.Once
}

func (p *printed) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte(p.mark)) {
		p.once.Do(func() { close(p.seen) })
	}
	return p.w.Write(b)
}

// D-330: the slow gate's reason is printed as soon as the gate fails and CI's
// as soon as CI does, each exactly once, whichever ends first; the run still
// waits for both and returns its usual code. Each case fixes the order: one side
// does not go on until the other's line is out.
func TestShipSlowGateReasonPrintedAtOnce(t *testing.T) {
	const slow = "[ship] slow gate failed: advisor BLOCK: x.go drops the error\n"
	const ciFailed = "[ship] CI failed: CI run 107 concluded failure"
	for _, c := range []struct {
		name    string
		ciFirst bool
		ciFails bool
		code    int
		want    []string // in this order
	}{
		{"gate first, ci passes", false, false, 11, []string{slow}},
		{"gate first, ci fails", false, true, 20, []string{slow, ciFailed + "\n"}},
		{"ci first", true, true, 20, []string{ciFailed + "; waiting for the slow gate to finish\n", slow}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.shipOne(t)
			r.ci.script = [][]Run{{r.pass(7, 1)}}
			if c.ciFails {
				r.ci.script = [][]Run{{r.fail(7, 1)}, {r.fail(7, 2)}}
			}
			first := &printed{w: r.out, mark: c.want[0], seen: make(chan struct{})}
			r.Out = SyncWriter(first)
			if c.ciFirst {
				r.gates.slowRelease = first.seen
			} else {
				r.ci.onPoll = func(int) { <-first.seen }
			}
			r.gates.slowErr = errString("advisor BLOCK: x.go drops the error")
			t.Cleanup(drive(r.clk, 20*time.Second))
			if code := r.run(t, "task/s"); code != c.code {
				t.Fatalf("exit %d, want %d:\n%s", code, c.code, r.out)
			}
			out, at := r.out.String(), 0
			for _, w := range c.want {
				i := strings.Index(out[at:], w)
				if i < 0 || strings.Count(out, w) != 1 {
					t.Fatalf("want %q once, in order:\n%s", w, out)
				}
				at += i + len(w)
			}
			if n := strings.Count(out, "x.go drops the error") + strings.Count(out, "CI failed:"); n != len(c.want) {
				t.Errorf("%d reason lines, want %d:\n%s", n, len(c.want), out)
			}
		})
	}
}

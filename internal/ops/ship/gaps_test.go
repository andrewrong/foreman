package ship

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/ops"
)

// greenScript scripts a CI that passes at once and a deploy that goes live
// healthy; the CI stamps its runs with the clock at poll time, so a clock that
// other ships advance does not age them.
func (r *rig) greenScript(t *testing.T) {
	t.Helper()
	r.ci.script = [][]Run{{r.pass(7, 1)}}
	r.ci.now = r.clk.Now
	r.dep.current = []Current{{Healthy: true}}
	r.dep.sha = func() string { return must(t, r.remote, "rev-parse", "dev/v1") }
}

// green is greenScript plus a driver that advances the fake clock until the
// test ends.
func (r *rig) green(t *testing.T) {
	t.Helper()
	r.greenScript(t)
	t.Cleanup(drive(r.clk, 20*time.Second))
}

func (r *rig) hasRef(g Git, ref string) bool {
	_, err := g.Run(context.Background(), "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

func (r *rig) hasFile(t *testing.T, g Git, rev, file string) bool {
	t.Helper()
	_, err := g.Run(context.Background(), "cat-file", "-e", rev+":"+file)
	return err == nil
}

// test:ship-red-drops-failing-branch (D-329): a branch whose red check fails is
// dropped before the merge; the other branches still merge, pass CI and ship.
// The dropped branch is neither merged, nor passed to the gates, nor cleaned up.
func TestShipRedDropsFailingBranch(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "only-a.txt", "a\n")
	r.taskBranch(t, "task/b", "b.txt", "b\n")
	wt := filepath.Join(t.TempDir(), "wt-a")
	must(t, r.work, "worktree", "add", "-q", wt, "task/a")
	r.gates.red = map[string]error{"task/a": errString("red check failed for task/a")}
	r.green(t)

	if code := r.run(t, "task/a", "task/b"); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, r.out)
	}
	if !r.hasFile(t, r.remote, "dev/v1", "b.txt") || r.hasFile(t, r.remote, "dev/v1", "only-a.txt") {
		t.Errorf("dev/v1 must hold b.txt and not a.txt:\n%s", must(t, r.remote, "ls-tree", "-r", "--name-only", "dev/v1"))
	}
	if got := r.gates.input.Branches; len(got) != 1 || got[0].Name != "task/b" {
		t.Errorf("gate input branches = %+v, want only task/b", got)
	}
	out := r.out.String()
	if !strings.Contains(out, "dropped task/a: red check failed") || !strings.Contains(out, "--no-red-check task/a") {
		t.Errorf("drop line missing or without the way out:\n%s", out)
	}
	if strings.Contains(out, "merged task/a") {
		t.Errorf("dropped branch was merged:\n%s", out)
	}
	if rec := r.latest(t); len(rec.Dropped) != 1 || rec.Dropped[0] != "task/a" || rec.Exit != 0 {
		t.Errorf("record = %+v, want Dropped=[task/a]", rec)
	}
	if !r.hasRef(r.work, "refs/heads/task/a") {
		t.Error("branch of a dropped task was deleted")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree of a dropped task was removed: %v", err)
	}
	if r.hasRef(r.work, "refs/heads/task/b") {
		t.Error("shipped branch task/b should be cleaned up")
	}
}

// test:ship-red-all-dropped (D-329): when the red check drops every branch the
// run ends with exit 11 before merging, gating or touching CI.
func TestShipRedAllDropped(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.taskBranch(t, "task/b", "b.txt", "b\n")
	base := must(t, r.work, "rev-parse", "HEAD")
	r.gates.red = map[string]error{"task/a": errString("x"), "task/b": errString("y")}
	if code := r.run(t, "task/a", "task/b"); code != ExitGate {
		t.Fatalf("exit %d, want 11:\n%s", code, r.out)
	}
	if !strings.Contains(r.out.String(), "no branch left after red check") {
		t.Errorf("missing message:\n%s", r.out)
	}
	if r.gates.fast != 0 || r.ci.polls != 0 || r.dep.deployed != 0 {
		t.Errorf("fast=%d polls=%d deployed=%d, all must be 0", r.gates.fast, r.ci.polls, r.dep.deployed)
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD moved to %s", head)
	}
	if rec := r.latest(t); rec.Exit != ExitGate || len(rec.Dropped) != 2 {
		t.Errorf("record = %+v", rec)
	}
}

// test:ship-no-red-check (D-329): --no-red-check <branch> skips the check for
// that branch only, says so, and must name a branch of this run.
func TestShipNoRedCheck(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.taskBranch(t, "task/b", "b.txt", "b\n")
	r.gates.red = map[string]error{"task/a": errString("would fail"), "task/b": errString("fails too")}
	r.NoRedCheck = []string{"task/a"}
	r.DryRun = true
	if code := r.run(t, "task/a", "task/b"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if strings.Join(r.gates.redCalls, ",") != "task/b" {
		t.Errorf("red checked %v, want only task/b", r.gates.redCalls)
	}
	if got := r.gates.input.Branches; len(got) != 1 || got[0].Name != "task/a" {
		t.Errorf("gate input = %+v, want task/a only (task/b dropped)", got)
	}
	out := r.out.String()
	if !strings.Contains(out, "red check skipped for task/a (--no-red-check)") || !strings.Contains(out, "dropped task/b") {
		t.Errorf("decision lines missing:\n%s", out)
	}
	r.NoRedCheck = []string{"task/zzz"}
	if code := r.run(t, "task/a"); code != ExitPrecondition {
		t.Errorf("--no-red-check naming a branch outside the run: exit %d, want 2", code)
	}
}

// revertRig leaves dev with a commit that changed rev.txt and a task branch cut
// after it that puts the file back as it was before that commit.
func revertRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	commit(t, r.work, "rev.txt", "v1\n")
	commit(t, r.work, "rev.txt", "v2\n")
	must(t, r.work, "push", "origin", "dev/v1")
	must(t, r.work, "checkout", "-b", "task/rv", "dev/v1")
	commit(t, r.work, "rev.txt", "v1\n")
	must(t, r.work, "checkout", "dev/v1")
	return r
}

// test:ship-revert-gate (D-329): a branch that puts a file back to how it was
// before a recent dev commit ends with exit 11 before merging; SHIP_ALLOW_REVERT
// turns the refusal into a warning.
func TestShipRevertGate(t *testing.T) {
	r := revertRig(t)
	base := must(t, r.work, "rev-parse", "HEAD")
	if code := r.run(t, "task/rv"); code != ExitGate {
		t.Fatalf("exit %d, want 11:\n%s", code, r.out)
	}
	out := r.out.String()
	if !strings.Contains(out, "branch task/rv reverts") || !strings.Contains(out, "rev.txt") || !strings.Contains(out, "revert gate failed for task/rv") {
		t.Errorf("revert not reported:\n%s", out)
	}
	if r.gates.fast != 0 {
		t.Error("gates ran after a revert refusal")
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD moved to %s", head)
	}

	r.AllowRevert, r.DryRun = true, true
	r.out.Reset()
	if code := r.run(t, "task/rv"); code != 0 {
		t.Fatalf("allowed: exit %d:\n%s", code, r.out)
	}
	if !strings.Contains(r.out.String(), "SHIP_ALLOW_REVERT=1: continuing despite reverts in task/rv") || r.gates.fast != 1 {
		t.Errorf("allow path:\n%s", r.out)
	}
}

// test:ship-dev-push-token (D-329): the dev push runs with
// FOREMAN_GATE_TOKEN_FILE set to the configured file, which the pre-push hook
// sees; the ci/dev push does not need it.
func TestShipDevPushToken(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/t", "t.txt", "t\n")
	logf := filepath.Join(t.TempDir(), "hook.log")
	hook := "#!/bin/sh\nwhile read lref lsha rref rsha; do echo \"$rref ${FOREMAN_GATE_TOKEN_FILE:-unset}\" >> " + logf + "; done\n"
	if err := os.WriteFile(filepath.Join(r.work.Dir, ".git", "hooks", "pre-push"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	r.GateTokenFile = "/secrets/gate.token"
	r.NoDeploy = true
	r.green(t)
	if code := r.run(t, "task/t"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	got, _ := os.ReadFile(logf)
	if !strings.Contains(string(got), "refs/heads/dev/v1 /secrets/gate.token") {
		t.Errorf("pre-push hook saw:\n%s", got)
	}
	if strings.Contains(string(got), "refs/heads/ci/dev /secrets") {
		t.Errorf("token file leaked into the ci push:\n%s", got)
	}
}

// test:ship-push-carries-credential-env (D-462): both pushes of a real ship
// (ci/dev and dev) run with the credential environment the caller configured
// (PushEnv), which git and its hooks see; the fetch and the other git calls do
// not carry it. ops.Git alone drops the user's credential helper
// (GIT_CONFIG_GLOBAL is /dev/null), so without PushEnv an https origin asks
// for a username.
func TestShipPushCarriesCredentialEnv(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/t", "t.txt", "t\n")
	logf := filepath.Join(t.TempDir(), "hook.log")
	hook := "#!/bin/sh\nwhile read lref lsha rref rsha; do echo \"$rref ${FOREMAN_TEST_PUSH_AUTH:-unset}\" >> " + logf + "; done\n"
	if err := os.WriteFile(filepath.Join(r.work.Dir, ".git", "hooks", "pre-push"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	r.PushEnv = []string{"FOREMAN_TEST_PUSH_AUTH=present"}
	r.NoDeploy = true
	r.green(t)
	if code := r.run(t, "task/t"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	raw, _ := os.ReadFile(logf)
	got := string(raw)
	for _, want := range []string{"refs/heads/ci/dev present", "refs/heads/dev/v1 present"} {
		if !strings.Contains(got, want) {
			t.Errorf("pre-push hook saw:\n%s\nwant %q", got, want)
		}
	}
	if strings.Contains(r.out.String(), "present") {
		t.Errorf("credential env leaked into the output:\n%s", r.out)
	}
}

// test:ship-worktree-cleanup-lines (D-329): a locked clean worktree is unlocked
// and removed with its branch, each step is printed, and worktrees that stay
// are listed.
func TestShipWorktreeCleanupLines(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/c", "c.txt", "c\n")
	r.taskBranch(t, "task/d", "d.txt", "d\n")
	clean := filepath.Join(t.TempDir(), "wt-clean")
	dirty := filepath.Join(t.TempDir(), "wt-dirty")
	if p, err := filepath.EvalSymlinks(filepath.Dir(dirty)); err == nil {
		dirty = filepath.Join(p, "wt-dirty") // git prints the resolved path
	}
	must(t, r.work, "worktree", "add", "-q", clean, "task/c")
	must(t, r.work, "worktree", "lock", clean)
	must(t, r.work, "worktree", "add", "-q", dirty, "task/d")
	if err := os.WriteFile(filepath.Join(dirty, "wip.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.NoDeploy = true
	r.green(t)
	if code := r.run(t, "task/c", "task/d"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if _, err := os.Stat(clean); !os.IsNotExist(err) {
		t.Errorf("locked clean worktree not removed: %v", err)
	}
	if r.hasRef(r.work, "refs/heads/task/c") || !r.hasRef(r.work, "refs/heads/task/d") {
		t.Error("task/c must be deleted and task/d kept")
	}
	out := r.out.String()
	for _, want := range []string{"worktree removed (task/c)", "branch deleted (task/c)", "worktree kept (dirty): " + dirty, "worktrees left:\n  " + dirty} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// snapshot is everything a dry-run must leave as it found it.
type snapshot struct{ localRefs, remoteRefs, worktrees, status, head string }

func (r *rig) snap(t *testing.T) snapshot {
	t.Helper()
	return snapshot{
		localRefs:  must(t, r.work, "for-each-ref", "--format=%(refname) %(objectname)"),
		remoteRefs: must(t, r.remote, "for-each-ref", "--format=%(refname) %(objectname)"),
		worktrees:  must(t, r.work, "worktree", "list", "--porcelain"),
		status:     must(t, r.work, "status", "--porcelain"),
		head:       must(t, r.work, "rev-parse", "HEAD") + must(t, r.work, "branch", "--show-current"),
	}
}

// test:ship-dry-run-no-side-effects (D-329): a dry-run leaves refs, worktrees
// and the tree exactly as they were, makes no forge or deploy call, and prints
// what it would have pushed and deployed.
func TestShipDryRunNoSideEffects(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a.txt", "a\n")
	r.taskBranch(t, "task/b", "b.txt", "b\n")
	wt := filepath.Join(t.TempDir(), "wt-a")
	must(t, r.work, "worktree", "add", "-q", wt, "task/a")
	must(t, r.work, "worktree", "lock", wt)
	r.spec.onRegenerated = func() { // a regenerated tests.yaml makes the run commit on dev
		_ = os.WriteFile(filepath.Join(r.spec.dir, specTests), []byte("tests: regenerated\n"), 0o644)
	}
	r.gates.red = map[string]error{"task/b": errString("red")}
	before := r.snap(t)
	r.DryRun = true
	if code := r.run(t, "task/a", "task/b"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if after := r.snap(t); after != before {
		t.Errorf("dry-run changed the repository:\nbefore %+v\nafter  %+v", before, after)
	}
	if r.ci.polls != 0 || len(r.ci.reruns) != 0 || r.dep.deployed != 0 || r.dep.polls != 0 {
		t.Errorf("forge/deploy touched: polls=%d reruns=%v deployed=%d current=%d", r.ci.polls, r.ci.reruns, r.dep.deployed, r.dep.polls)
	}
	if r.gates.slow != 1 || r.gates.fast != 1 {
		t.Errorf("gates fast=%d slow=%d, want 1/1", r.gates.fast, r.gates.slow)
	}
	out := r.out.String()
	for _, want := range []string{"dropped task/b", "merged task/a", "would push ci/dev", "would push dev/v1", "would deploy", "dry-run OK"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "worktree removed") || strings.Contains(out, "branch deleted") {
		t.Errorf("dry-run reported a cleanup:\n%s", out)
	}
	if rec := r.latest(t); rec.Pushed != "" || rec.Exit != 0 {
		t.Errorf("record = %+v", rec)
	}
}

// test:ship-dry-run-same-decisions (D-329): dry-run and a real run over the same
// input make the same drop and merge decisions.
func TestShipDryRunSameDecisions(t *testing.T) {
	decisions := func(dry bool) string {
		r := newRig(t)
		r.taskBranch(t, "task/a", "a.txt", "a\n")
		r.taskBranch(t, "task/b", "b.txt", "b\n")
		r.gates.red = map[string]error{"task/a": errString("red")}
		r.NoDeploy = true
		r.DryRun = dry
		r.green(t)
		if code := r.run(t, "task/a", "task/b"); code != 0 {
			t.Fatalf("dry=%v exit %d:\n%s", dry, code, r.out)
		}
		var keep []string
		for _, l := range strings.Split(r.out.String(), "\n") {
			if strings.HasPrefix(l, "[ship] dropped ") || strings.HasPrefix(l, "[ship] merged ") {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n")
	}
	dry, real := decisions(true), decisions(false)
	if !strings.Contains(dry, "dropped task/a") || !strings.Contains(dry, "merged task/b") || strings.Contains(dry, "merged task/a") || dry != real {
		t.Errorf("decisions differ:\ndry-run:\n%s\nreal:\n%s", dry, real)
	}
}

// test:ship-only-deploy-dry-run (D-329): --only-deploy --dry-run says which
// commit it would deploy and deploys nothing.
func TestShipOnlyDeployDryRun(t *testing.T) {
	r := newRig(t)
	r.OnlyDeploy, r.DryRun = true, true
	if code := r.run(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	sha := must(t, r.remote, "rev-parse", "dev/v1")
	if !strings.Contains(r.out.String(), "would deploy "+sha[:7]) || r.dep.deployed != 0 || r.dep.polls != 0 {
		t.Errorf("deployed=%d polls=%d:\n%s", r.dep.deployed, r.dep.polls, r.out)
	}
}

// ageTree sets the mtime of dir and everything under it.
func ageTree(t *testing.T, dir string, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// test:ship-sweeps-idle-worktrees (D-452): after the shipped worktrees are
// cleaned, ship sweeps the idle agent worktrees under .claude/worktrees in
// process: an idle clean one is removed and reported, a recently modified one
// is kept, and a failing sweep is a warning, not a failed ship.
func TestShipSweepsIdleWorktrees(t *testing.T) {
	setup := func(t *testing.T) (r *rig, idle, fresh string) {
		r = newRig(t)
		r.shipOne(t)
		r.taskBranch(t, "task/idle", "i.txt", "i\n")
		r.taskBranch(t, "task/fresh", "f.txt", "f\n")
		base := filepath.Join(r.work.Dir, ".claude", "worktrees")
		if err := os.MkdirAll(base, 0o755); err != nil {
			t.Fatal(err)
		}
		idle, fresh = filepath.Join(base, "agent-idle"), filepath.Join(base, "agent-fresh")
		must(t, r.work, "worktree", "add", "-q", idle, "task/idle")
		must(t, r.work, "worktree", "add", "-q", fresh, "task/fresh")
		now := r.clk.Now()
		ageTree(t, idle, now.Add(-10*time.Hour))
		ageTree(t, fresh, now.Add(-time.Hour))
		r.green(t)
		return r, idle, fresh
	}
	t.Run("removes idle keeps fresh", func(t *testing.T) {
		r, idle, fresh := setup(t)
		if code := r.run(t, "task/s"); code != 0 {
			t.Fatalf("exit %d:\n%s", code, r.out)
		}
		out := r.out.String()
		if _, err := os.Stat(idle); !os.IsNotExist(err) {
			t.Errorf("idle worktree not removed: %v\n%s", err, out)
		}
		if _, err := os.Stat(fresh); err != nil {
			t.Errorf("recently modified worktree removed: %v", err)
		}
		if !strings.Contains(out, "removed ") || !strings.Contains(out, "agent-idle (clean)") || strings.Contains(out, "keep ") {
			t.Errorf("want only the removed line for the idle worktree:\n%s", out)
		}
		if !r.hasRef(r.work, "refs/heads/task/idle") {
			t.Error("the sweep must keep branches")
		}
	})
	t.Run("sweep error is a warning", func(t *testing.T) {
		r, idle, _ := setup(t)
		r.Sweeper = func(context.Context, ops.SweepOptions, io.Writer) error { return errString("boom") }
		if code := r.run(t, "task/s"); code != 0 {
			t.Fatalf("exit %d:\n%s", code, r.out)
		}
		if out := r.out.String(); !strings.Contains(out, "worktree sweep failed: boom") {
			t.Errorf("no warning:\n%s", out)
		}
		if _, err := os.Stat(idle); err != nil {
			t.Errorf("idle worktree gone although the sweep failed: %v", err)
		}
	})
}

// test:ship-push-env-from-origin (D-462): RemoteEnv hands the auth builder the
// URL the repository's remote really has, and returns what it builds.
func TestShipPushEnvFromOrigin(t *testing.T) {
	r := newRig(t)
	must(t, r.work, "remote", "add", "web", "https://example.test/o/r.git")
	var seen string
	env, err := r.work.RemoteEnv(context.Background(), "web", func(u string) ([]string, error) {
		seen = u
		return []string{"K=v"}, nil
	})
	if err != nil || seen != "https://example.test/o/r.git" || len(env) != 1 || env[0] != "K=v" {
		t.Errorf("env %v err %v url %q", env, err, seen)
	}
	if _, err := r.work.RemoteEnv(context.Background(), "nope", func(string) ([]string, error) { return nil, nil }); err == nil {
		t.Error("an unknown remote must be an error, not a silent no-credential push")
	}
}

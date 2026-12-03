package ship

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (r *rig) run(t *testing.T, branches ...string) int {
	t.Helper()
	r.Branches = branches
	return r.Ship.Run(context.Background())
}

func (r *rig) latest(t *testing.T) Record {
	t.Helper()
	rec, err := Latest(r.logDir)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// test:ship-refusals (D-267): protected branches, unknown skips (only size,
// deadcode and advisor may be skipped), a dirty tree, a stale local dev and a
// held lock all end with exit 2 before anything is merged.
func TestShipRefusals(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/a", "a1.txt", "1\n")
	for _, b := range []string{"main", "design/v1-spec", "dev/v1"} {
		if code := r.run(t, b); code != 2 {
			t.Errorf("branch %s: exit %d, want 2", b, code)
		}
	}
	r.Skip = []string{"redcheck"}
	if code := r.run(t, "task/a"); code != 2 {
		t.Errorf("skip redcheck: exit %d, want 2", code)
	}
	r.Skip = []string{"size", "deadcode", "advisor"}
	if err := os.WriteFile(filepath.Join(r.work.Dir, "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := r.run(t, "task/a"); code != 2 {
		t.Errorf("dirty tree: exit %d, want 2", code)
	}
	if err := os.Remove(filepath.Join(r.work.Dir, "dirty.txt")); err != nil {
		t.Fatal(err)
	}

	// local dev behind the remote
	other := Git{Dir: filepath.Join(t.TempDir(), "other"), Env: identity()}
	must(t, Git{Dir: filepath.Dir(other.Dir), Env: identity()}, "clone", "-b", "dev/v1", r.remote.Dir, other.Dir)
	commit(t, other, "late.txt", "late\n")
	must(t, other, "push", "origin", "dev/v1")
	if code := r.run(t, "task/a"); code != 2 {
		t.Errorf("behind remote: exit %d, want 2", code)
	}
	must(t, r.work, "merge", "--ff-only", "origin/dev/v1")

	unlock, err := Lock(r.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if code := r.run(t, "task/a"); code != 2 {
		t.Errorf("lock held: exit %d, want 2", code)
	}
	if r.gates.fast != 0 {
		t.Error("a refused ship must not reach the gates")
	}
}

// test:ship-recover-before-clean-check (D-267): a crashed earlier ship left a
// half merge and an unfinished record; the next run restores BASE first and then
// proceeds, instead of refusing on the dirty tree.
func TestShipRecoverBeforeCleanCheck(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/ok", "ok.txt", "ok\n")
	must(t, r.work, "checkout", "-b", "task/c", "dev/v1")
	commit(t, r.work, "a.txt", "task\n")
	must(t, r.work, "checkout", "dev/v1")
	commit(t, r.work, "a.txt", "dev\n")
	must(t, r.work, "push", "origin", "dev/v1")
	base := must(t, r.work, "rev-parse", "HEAD")
	if _, err := r.work.Run(context.Background(), "merge", "--no-ff", "--no-edit", "task/c"); err == nil {
		t.Fatal("expected a conflicting merge")
	}
	if err := NewRecorder(r.logDir, r.clk).Save(Record{ID: "crashed", Base: base, Phase: "merge"}); err != nil {
		t.Fatal(err)
	}
	r.DryRun = true
	if code := r.run(t, "task/ok"); code != 0 {
		t.Fatalf("exit %d, want 0 after recovery; output:\n%s", code, r.out)
	}
	if !strings.Contains(r.out.String(), "recovered") {
		t.Errorf("recovery not reported:\n%s", r.out)
	}
	old, err := readRecord(filepath.Join(r.logDir, "crashed.json"))
	if err != nil || old.Ended.IsZero() {
		t.Errorf("crashed record not closed: %+v %v", old, err)
	}
}

// test:ship-conflict-exit (D-267): a real conflict exits 10, the record names
// the files, and dev is back at BASE with a clean tree.
func TestShipConflictExit(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/x", "a.txt", "from task\n")
	commit(t, r.work, "a.txt", "from dev\n")
	must(t, r.work, "push", "origin", "dev/v1")
	base := must(t, r.work, "rev-parse", "HEAD")
	if code := r.run(t, "task/x"); code != 10 {
		t.Fatalf("exit %d, want 10:\n%s", code, r.out)
	}
	rec := r.latest(t)
	if rec.Exit != 10 || len(rec.Conflicts) != 1 || rec.Conflicts[0] != "a.txt" {
		t.Errorf("record = %+v", rec)
	}
	if !strings.Contains(r.out.String(), "a.txt") {
		t.Errorf("conflict file not printed:\n%s", r.out)
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD %s, want BASE %s", head, base)
	}
	if st := must(t, r.work, "status", "--porcelain"); st != "" {
		t.Errorf("dirty after exit 10: %q", st)
	}
}

// test:ship-spec-automerge (D-267): two branches that both append to
// spec/decisions.yaml merge by union, tests.yaml is regenerated and the spec
// lint runs; the merged file keeps both appended entries.
func TestShipSpecAutomerge(t *testing.T) {
	r := newRig(t)
	if err := os.MkdirAll(filepath.Join(r.work.Dir, "spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit(t, r.work, "spec/decisions.yaml", "- id: D-1\n")
	commit(t, r.work, "spec/tests.yaml", "tests: 0\n")
	must(t, r.work, "push", "origin", "dev/v1")
	for _, b := range []string{"one", "two"} {
		must(t, r.work, "checkout", "-b", "task/"+b, "dev/v1")
		commit(t, r.work, "spec/decisions.yaml", "- id: D-1\n- id: D-"+b+"\n")
		commit(t, r.work, "spec/tests.yaml", "tests: "+b+"\n")
		must(t, r.work, "checkout", "dev/v1")
	}
	r.DryRun = true
	r.spec.onRegenerated = func() {
		_ = os.WriteFile(filepath.Join(r.work.Dir, "spec/tests.yaml"), []byte("tests: regenerated\n"), 0o644)
	}
	var seen string
	r.gates.onFast = func() {
		b, _ := os.ReadFile(filepath.Join(r.work.Dir, "spec/decisions.yaml"))
		seen = string(b)
	}
	if code := r.run(t, "task/one", "task/two"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if !strings.Contains(seen, "D-one") || !strings.Contains(seen, "D-two") {
		t.Errorf("decisions at gate time lack one side:\n%s", seen)
	}
	if r.spec.lint == 0 || r.spec.regen == 0 {
		t.Errorf("regen=%d lint=%d, both must run", r.spec.regen, r.spec.lint)
	}
}

// test:ship-dry-run-restores (D-267): dry-run merges, runs both gates, pushes
// nothing and leaves dev at BASE.
func TestShipDryRunRestores(t *testing.T) {
	r := newRig(t)
	r.DryRun = true
	r.taskBranch(t, "task/d", "d.txt", "d\n")
	base := must(t, r.work, "rev-parse", "HEAD")
	if code := r.run(t, "task/d"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if r.gates.fast != 1 || r.gates.slow != 1 {
		t.Errorf("gates fast=%d slow=%d, want 1/1", r.gates.fast, r.gates.slow)
	}
	if len(r.gates.input.Branches) != 1 || r.gates.input.Branches[0].Name != "task/d" || r.gates.input.Branches[0].MergeBase != base || r.gates.input.Base != base {
		t.Errorf("gate input = %+v", r.gates.input)
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD %s, want BASE %s", head, base)
	}
	if got := must(t, r.remote, "rev-parse", "dev/v1"); got != base {
		t.Errorf("remote moved: %s", got)
	}
	if _, err := r.remote.Run(context.Background(), "rev-parse", "ci/dev"); err == nil {
		t.Error("dry-run pushed ci/dev")
	}
}

// test:ship-gate-failure-exit (D-267): a failing fast gate exits 11 and restores
// BASE before CI is ever involved.
func TestShipGateFailureExit(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/f", "f.txt", "f\n")
	base := must(t, r.work, "rev-parse", "HEAD")
	r.gates.fastErr = errString("gofmt: f.go")
	if code := r.run(t, "task/f"); code != 11 {
		t.Fatalf("exit %d, want 11", code)
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD %s, want BASE", head)
	}
	if r.ci.polls != 0 {
		t.Error("CI was polled after a failed fast gate")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// test:ship-process-group-guard (D-267): ship refuses to run in the process
// group of the live foreman service, whose deploy would signal it.
func TestShipProcessGroupGuard(t *testing.T) {
	if err := CheckProcessGroup(100, 100); err == nil {
		t.Error("same group accepted")
	}
	if err := CheckProcessGroup(100, 200); err != nil {
		t.Errorf("different group refused: %v", err)
	}
	if err := CheckProcessGroup(100, 0); err != nil {
		t.Errorf("unknown service group must not refuse: %v", err)
	}
	r := newRig(t)
	r.taskBranch(t, "task/g", "g.txt", "g\n")
	r.ProcGuard = func() error { return errString("same process group") }
	if code := r.run(t, "task/g"); code != 2 {
		t.Errorf("guard failure: exit %d, want 2", code)
	}
}

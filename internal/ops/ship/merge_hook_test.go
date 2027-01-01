package ship

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// test:ship-merge-commits-fresh-tests-yaml (D-423): two branches that each add a
// test merge cleanly but leave spec/tests.yaml stale; the run regenerates it and
// commits it through the repository's pre-commit hook, which checks freshness
// the way the real hook does. The commit has to land with both new tests in it,
// although ship runs git (and so the hook) with a scrubbed environment (LC_ALL=C).
func TestShipMergeCommitsFreshTestsYaml(t *testing.T) {
	if _, err := exec.LookPath("ruby"); err != nil {
		t.Skip("ruby not installed")
	}
	r := newRig(t)
	_, self, _, _ := runtime.Caller(0)
	tool, err := os.ReadFile(filepath.Join(filepath.Dir(self), "..", "..", "..", "tools", "testtrace.rb"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"tools", "spec/design"} {
		if err := os.MkdirAll(filepath.Join(r.work.Dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	commit(t, r.work, "tools/testtrace.rb", string(tool))
	commit(t, r.work, specDecisions, "decisions:\n- id: D-1\n  status: active\n  enforced_by: sandbox\n")
	commit(t, r.work, "spec/constitution.yaml", "rules:\n- id: C-01\n  status: active\n  enforced_by: sandbox\n")
	regen := func(dir string) error { // the gate's own step: a UTF-8 environment
		c := exec.Command("ruby", "-E", "UTF-8", "tools/testtrace.rb", "--write")
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Logf("testtrace --write: %s", out)
		}
		return err
	}
	if err := regen(r.work.Dir); err != nil {
		t.Fatal(err)
	}
	must(t, r.work, "add", specTests)
	must(t, r.work, "commit", "-m", "seed tests.yaml")
	must(t, r.work, "push", "origin", "dev/v1")
	for _, n := range []string{"one", "two"} {
		must(t, r.work, "checkout", "-b", "task/"+n, "dev/v1")
		_ = os.MkdirAll(filepath.Join(r.work.Dir, "spec", "design"), 0o755)
		commit(t, r.work, "spec/design/"+n+".yaml", "id: "+n+"\nnote: test:"+n+"-thing\n")
		commit(t, r.work, n+"_test.go", "package x\n\nfunc Test"+strings.ToUpper(n[:1])+n[1:]+"Thing(t *testing.T) {}\n")
		must(t, r.work, "checkout", "dev/v1")
	}
	hook := "#!/bin/sh\nruby tools/testtrace.rb --check </dev/null >/dev/null || exit 1\n"
	if err := os.WriteFile(filepath.Join(r.work.Dir, ".git", "hooks", "pre-commit"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	r.spec.onRegenerated = func() {
		if err := regen(r.spec.dir); err != nil {
			t.Errorf("regenerate: %v", err)
		}
	}
	r.NoDeploy = true
	r.NoRedCheck = []string{"task/one", "task/two"}
	r.green(t)
	if code := r.run(t, "task/one", "task/two"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	got := must(t, r.remote, "show", "dev/v1:"+specTests)
	for _, want := range []string{"test:one-thing", "test:two-thing"} {
		if !strings.Contains(got, want) {
			t.Errorf("pushed tests.yaml lacks %s:\n%s", want, got)
		}
	}
	if subj := must(t, r.remote, "log", "-1", "--format=%s", "dev/v1"); subj != "spec: regenerate tests.yaml after merge" {
		t.Errorf("dev tip = %q, want the regenerate commit", subj)
	}
}

// test:ship-merge-hook-refusal (D-725): a git hook that refuses the merge commit
// is not a conflict: the run says a commit hook refused, prints what the hook
// said, never asks for a rebase, exits 11 and leaves nothing behind. Both the
// clean merge and the commit of an auto-resolved spec conflict.
func TestShipMergeHookRefusal(t *testing.T) {
	r := newRig(t)
	if err := os.MkdirAll(filepath.Join(r.work.Dir, "spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit(t, r.work, specDecisions, "- id: D-1\n")
	commit(t, r.work, specTests, "tests: []\n")
	must(t, r.work, "push", "origin", "dev/v1")
	r.taskBranch(t, "task/clean", "c.txt", "c\n")
	r.taskBranch(t, "task/spec", specDecisions, "- id: D-1\n- id: D-2\n")
	commit(t, r.work, specDecisions, "- id: D-1\n- id: D-3\n")
	must(t, r.work, "push", "origin", "dev/v1")
	base := must(t, r.work, "rev-parse", "HEAD")
	hook := []byte("#!/bin/sh\necho 'leak.txt:3: email'\nexit 1\n")
	for _, name := range []string{"pre-merge-commit", "pre-commit"} {
		if err := os.WriteFile(filepath.Join(r.work.Dir, ".git", "hooks", name), hook, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, branch := range []string{"task/clean", "task/spec"} {
		r.out.Reset()
		code := r.run(t, branch)
		out := r.out.String()
		if code != ExitGate {
			t.Errorf("%s: exit %d, want %d:\n%s", branch, code, ExitGate, out)
		}
		for _, want := range []string{"a commit hook refused the merge of " + branch, "leak.txt:3: email"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: output lacks %q:\n%s", branch, want, out)
			}
		}
		if strings.Contains(out, "rebase") || strings.Contains(out, "conflict merging") {
			t.Errorf("%s: reported as a conflict:\n%s", branch, out)
		}
		if rec := r.latest(t); rec.Exit != ExitGate || len(rec.Conflicts) != 0 {
			t.Errorf("%s: record = %+v", branch, rec)
		}
		if wl := must(t, r.work, "worktree", "list", "--porcelain"); strings.Count(wl, "worktree ") != 1 {
			t.Errorf("%s: worktrees left:\n%s", branch, wl)
		}
		if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
			t.Errorf("%s: HEAD moved to %s", branch, head)
		}
		if got := must(t, r.remote, "rev-parse", "dev/v1"); got != base {
			t.Errorf("%s: origin dev moved to %s", branch, got)
		}
	}
}

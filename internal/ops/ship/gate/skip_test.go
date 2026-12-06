package gate

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

const sharedBase = "package a\n\nfunc S1() int { return 0 }\n\n\n\n\nfunc S2() int { return 0 }\n"

// twoBranches builds task/a (touches a/da.go and the top of a/shared.go) and
// task/b (touches a/db.go and the bottom of a/shared.go) off the same base and
// merges both, returning the combined gate input.
func twoBranches(t *testing.T) (*repo, ship.GateInput) {
	t.Helper()
	r := newRepo(t)
	r.write("a/shared.go", sharedBase)
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "shared")
	a := r.branch("task/a", "add alpha", map[string]string{
		"a/da.go":     "package a\n\nfunc Da() int { return 4 }\n",
		"a/shared.go": strings.Replace(sharedBase, "S1() int { return 0 }", "S1() int { return 1 }", 1),
	})
	b := r.branch("task/b", "add beta", map[string]string{
		"a/db.go":     "package a\n\nfunc Db() int { return 5 }\n",
		"a/shared.go": strings.Replace(sharedBase, "S2() int { return 0 }", "S2() int { return 2 }", 1),
	})
	in := ship.GateInput{Base: a.Base, Branches: []ship.Branch{a.Branches[0], b.Branches[0]}, Skip: map[string]bool{}}
	r.git("merge", "-q", "--no-ff", "-m", "merge a", "task/a")
	r.git("merge", "-q", "--no-ff", "-m", "merge b", "task/b")
	return r, in
}

func skipDeadcode(in ship.GateInput, names ...string) ship.GateInput {
	out := in
	out.Branches = append([]ship.Branch(nil), in.Branches...)
	for i := range out.Branches {
		for _, n := range names {
			if out.Branches[i].Name == n {
				out.Branches[i].NoDeadcode = true
			}
		}
	}
	return out
}

// test:ship-gate-deadcode-per-branch (D-330): a new unreachable func is excused
// only when every branch whose diff touches its file has --no-deadcode; a file
// touched by a non-skipped branch, by both with one skipped, or by no branch at
// all still blocks. An excused run lists what it let through.
func TestShipGateDeadcodePerBranch(t *testing.T) {
	r, in := twoBranches(t)
	ctx := context.Background()
	cases := []struct {
		name    string
		report  string
		skip    []string
		blocked bool
	}{
		{"only in skipped branch", "a/da.go:3:6: unreachable func: Da", []string{"task/a"}, false},
		{"only in non-skipped branch", "a/db.go:3:6: unreachable func: Db", []string{"task/a"}, true},
		{"shared file, one skipped", "a/shared.go:3:6: unreachable func: S1", []string{"task/a"}, true},
		{"shared file, both skipped", "a/shared.go:3:6: unreachable func: S1", []string{"task/a", "task/b"}, false},
		{"file no branch touched", "other/z.go:1:1: unreachable func: Z", []string{"task/a", "task/b"}, true},
		{"nothing skipped", "a/da.go:3:6: unreachable func: Da", nil, true},
	}
	for _, c := range cases {
		r.out.Reset()
		r.g.Config.DeadcodeBin = stubDeadcode(t, "echo '"+c.report+"'")
		err := r.g.dead(ctx, skipDeadcode(in, c.skip...))
		if (err != nil) != c.blocked {
			t.Errorf("%s: blocked=%v, err=%v\n%s", c.name, c.blocked, err, r.out)
			continue
		}
		file, fn, _ := strings.Cut(c.report, ":")
		if c.blocked && !strings.Contains(err.Error(), file+": unreachable func: "+fn[strings.LastIndex(fn, " ")+1:]) {
			t.Errorf("%s: error does not name the func: %v", c.name, err)
		}
		out := r.out.String()
		if !c.blocked && (!strings.Contains(out, "new unreachable funcs only in --no-deadcode branches:") || !strings.Contains(out, "skipped: "+file+": unreachable func:")) {
			t.Errorf("%s: excused funcs not listed:\n%s", c.name, out)
		}
	}
	r.out.Reset()
	r.g.Config.DeadcodeBin = stubDeadcode(t, "true")
	if err := r.g.dead(ctx, in); err != nil || !strings.Contains(r.out.String(), "no new unreachable funcs") {
		t.Errorf("nothing new: err=%v\n%s", err, r.out)
	}
}

// recAdvisor records every brief it was sent.
type recAdvisor struct {
	reply   string
	prompts []string
}

func (f *recAdvisor) Oneshot(_ context.Context, s claude.OneshotSpec) (claude.OneshotResult, error) {
	f.prompts = append(f.prompts, s.Prompt)
	return claude.OneshotResult{Text: f.reply}, nil
}

// test:ship-gate-advisor-per-branch (D-330): a --no-advisor branch is not sent to
// the advisor and says so; the other branch is still reviewed and can still
// block; with every branch skipped the advisor is never called.
func TestShipGateAdvisorPerBranch(t *testing.T) {
	r, in := twoBranches(t)
	ctx := context.Background()
	ad := &recAdvisor{reply: "FINDING {\"file\":\"a/db.go\",\"symbol\":\"Db\",\"line\":3,\"rule\":\"1\",\"reason\":\"bad code\"}\nVERDICT: BLOCK"}
	r.g.Config.Advisor = ad
	in.Branches[0].NoAdvisor = true
	err := r.g.advise(ctx, in)
	if err == nil || !strings.Contains(err.Error(), "task/b") || strings.Contains(err.Error(), "task/a:") {
		t.Errorf("BLOCK of the reviewed branch: err = %v", err)
	}
	if len(ad.prompts) != 1 || !strings.Contains(ad.prompts[0], "add beta") || strings.Contains(ad.prompts[0], "add alpha") {
		t.Errorf("advisor briefs = %d, want only task/b's", len(ad.prompts))
	}
	if !strings.Contains(r.out.String(), "advisor skipped (task/a, --no-advisor)") {
		t.Errorf("skip not reported:\n%s", r.out)
	}
	ad.prompts = nil
	in.Branches[1].NoAdvisor = true
	if err := r.g.advise(ctx, in); err != nil || len(ad.prompts) != 0 {
		t.Errorf("all skipped: err=%v calls=%d", err, len(ad.prompts))
	}
}

// test:ship-gate-srt-go-root (D-330): the sandbox tests get FOREMAN_TEST_GO_ROOT
// derived from `go env GOROOT` (as ship.sh does), without any path in the
// config; a value the config already sets is not overridden.
func TestShipGateSrtGoRoot(t *testing.T) {
	r := newRepo(t)
	body := "package s\n\nimport (\n\t\"os\"\n\t\"path/filepath\"\n\t\"testing\"\n)\n\n" +
		"func TestNeedsRoot(t *testing.T) {\n\troot := os.Getenv(\"FOREMAN_TEST_GO_ROOT\")\n\tif root == \"\" {\n\t\tt.Skip(\"FOREMAN_TEST_GO_ROOT not set\")\n\t}\n" +
		"\tif _, err := os.Stat(filepath.Join(root, \"bin\", \"go\")); err != nil {\n\t\tt.Fatalf(\"not a Go root: %v\", err)\n\t}\n}\n"
	r.write("s/s_test.go", body)
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "s")
	r.g.Config.SRT = SRT{Tests: []string{"TestNeedsRoot"}, Pkgs: []string{"./s"}}
	if err := r.g.srt(context.Background()); err != nil {
		t.Fatalf("derived Go root: %v\n%s", err, r.out)
	}
	r.g.Config.SRT.Env = []string{"FOREMAN_TEST_GO_ROOT=/nonexistent"}
	if err := r.g.srt(context.Background()); err == nil {
		t.Error("an explicit FOREMAN_TEST_GO_ROOT must win over the derived one")
	}
}

// test:ship-gate-slow-collects-failures (D-330): a failing quality gate does not
// hide a failing relevant test or sandbox test; Slow reports all of them.
func TestShipGateSlowCollectsFailures(t *testing.T) {
	r := newRepo(t)
	r.write("b/b.go", "package b\n\nimport \"example.com/t/a\"\n\nfunc B() int { return a.A() }\n")
	r.write("b/b_test.go", "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 1 {\n\t\tt.Fatal(\"B changed\")\n\t}\n}\n")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "add b")
	in := r.branch("task/rel", "rel", map[string]string{"a/a.go": "package a\n\nfunc A() int { return 2 }\n"})
	r.merge(in)
	r.g.Config.DeadcodeBin = stubDeadcode(t, "echo 'a/a.go:3:6: unreachable func: Fresh'")
	r.g.Config.SRT = SRT{Tests: []string{"TestMissing"}, Pkgs: []string{"./a"}}
	err := r.g.Slow(context.Background(), in)
	if err == nil {
		t.Fatalf("Slow passed\n%s", r.out)
	}
	for _, want := range []string{"a/a.go: unreachable func: Fresh", "example.com/t/b", "sandbox tests not passed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

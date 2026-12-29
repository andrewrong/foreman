package failure

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// mailbox is the text of the notes waiting for window id, oldest first.
func mailbox(t *testing.T, home, id string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, "windows", id, "mailbox", "*.note"))
	slices.Sort(files)
	out := make([]string, len(files))
	for i, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(raw)
	}
	return out
}

func brokenFails(tests ...string) []stagecheck.PkgFailure {
	return []stagecheck.PkgFailure{{Pkg: "example.com/p/old", Tests: tests}}
}

// test:broken-base-note-once (D-682): tests that fail on the base branch leave
// one note for the project's requirement window, from either source; the same
// tests never twice until the base passed again, and a new one adds a note.
func TestBrokenBaseNoteOnce(t *testing.T) {
	r := newPreflightRig(t)
	home := t.TempDir()
	dir := filepath.Join(home, "windows", "p-req")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "window.toml"), []byte("kind = \"req\"\nproject = \"p\"\ncwd = \"/tmp\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var main []string
	broken := func() *BrokenBase {
		return &BrokenBase{Global: r.st.Global, Clock: r.clk, Home: home, Project: "p",
			Main: func(_ context.Context, text string) error { main = append(main, text); return nil }}
	}
	step := func(tests ...string) {
		Routing{Project: "p", Issues: NewIssueLog(t.TempDir(), r.clk), Broken: broken()}.
			MainFailed(stagecheck.MainFailure{Step: "R-p-1.s1", Base: "abcdef1234567", Failures: brokenFails(tests...)})
	}
	health := func(v stagecheck.Health) {
		r.h.Broken, r.verdict = broken(), v
		if _, err := r.h.Check(context.Background(), r.head); err != nil {
			t.Fatal(err)
		}
	}
	notes := func(want int) []string {
		t.Helper()
		got := mailbox(t, home, "p-req")
		if len(got) != want {
			t.Fatalf("%d notes, want %d: %q", len(got), want, got)
		}
		return got
	}

	step("TestOld")
	first := notes(1)[0]
	for _, want := range []string{"from: foreman", "项目 p", "example.com/p/old: TestOld", "abcdef1", "自 2027-01-15 08:00 UTC",
		"这些测试在主干上就是坏的，foreman 暂时放行；请判断是修代码还是改测试，提一个修复需求"} {
		if !strings.Contains(first, want) {
			t.Errorf("note lacks %q:\n%s", want, first)
		}
	}
	step("TestOld")
	health(stagecheck.Health{Failing: brokenFails("TestOld")})
	notes(1)

	many := []string{"TestOld"}
	for c := 'a'; c <= 'l'; c++ {
		many = append(many, "TestNew"+string(c))
	}
	r.clk.Advance(HealthEvery)
	health(stagecheck.Health{Failing: brokenFails(many...)})
	second := notes(2)[1]
	for _, want := range []string{"TestNewa", "另有 3 个", "自 2027-01-15 08:00 UTC"} {
		if !strings.Contains(second, want) {
			t.Errorf("second note lacks %q:\n%s", want, second)
		}
	}
	step("TestOld") // a step runs only part of the tests
	health(stagecheck.Health{Env: true, Command: []string{"go"}})
	health(stagecheck.Health{Command: []string{"lint"}}) // fails, but names no test
	step("TestNewl")
	notes(2)

	health(stagecheck.Health{OK: true})
	notes(2) // the mailbox cannot withdraw a note
	step("TestOld")
	notes(3)
	if len(main) != 0 {
		t.Errorf("main window notes with a requirement window present: %q", main)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	step("TestElse")
	if len(main) != 1 || !strings.Contains(main[0], "TestElse") {
		t.Errorf("main window notes without a requirement window = %q, want the note", main)
	}
}

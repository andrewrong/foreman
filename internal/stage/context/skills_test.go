package context

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// D-245: Request.Skills reach the session. Prepare writes each body under the run
// directory and the claude prompt carries it between the role prompt and context.md.
func TestPrepareInjectsSkills(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ad, err := claude.New(&gate.Lease{}, claude.Config{})
	if err != nil {
		t.Fatal(err)
	}
	env := Env{Adapter: ad, Launcher: launch.Launcher{SrtPath: "srt"}, Policy: policy.Inputs{ForemanHome: t.TempDir(), Path: "/usr/bin",
		SessionGit: policy.SessionGit{Name: "n", Email: "n@example.invalid", DefaultBranch: "main"}}}
	dir, err := os.MkdirTemp("", "sk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	p, err := env.Prepare(context.Background(), Request{SessionRepo: t.TempDir(), RunID: "r1", Role: "coder", Model: "m", RunDir: dir,
		Prompt: "ROLE PROMPT", Context: "CONTEXT BODY", Skills: []SkillText{{Name: "tdd", Body: "write the failing test first"}}})
	if err != nil {
		t.Fatal(err)
	}
	got := string(p.Inv.Stdin)
	i, j, k := strings.Index(got, "ROLE PROMPT"), strings.Index(got, `<skill name="tdd">`+"\nwrite the failing test first"), strings.Index(got, "CONTEXT BODY")
	if i < 0 || j < i || k < j {
		t.Fatalf("prompt must hold role prompt, then the tdd skill, then context (%d %d %d):\n%s", i, j, k, got)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "skills", "tdd.md")); err != nil || !strings.Contains(string(b), "failing test first") {
		t.Errorf("skill file in the run dir: %q, %v", b, err)
	}
}

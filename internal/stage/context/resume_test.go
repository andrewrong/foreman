package context

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// D-230: a resume_session file in the run directory makes the model session
// continue that harness session; without it the run starts fresh.
func TestPrepareReadsResumeSession(t *testing.T) {
	// Prepare resolves claude on PATH (D-084); CI has none installed.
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
	argv := func(resume string) []string {
		dir, err := os.MkdirTemp("", "rs") // short: RunTmp has a socket path limit
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		if resume != "" {
			if err := os.WriteFile(filepath.Join(dir, ResumeFile), []byte(resume), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		p, err := env.Prepare(context.Background(), Request{SessionRepo: t.TempDir(), RunID: "r1", Role: "coder", Model: "m", RunDir: dir, Prompt: "p", Context: "c"})
		if err != nil {
			t.Fatal(err)
		}
		return p.Inv.Argv
	}
	got := argv("abc-123\n")
	if i := slices.Index(got, "--resume"); i < 0 || got[i+1] != "abc-123" {
		t.Fatalf("argv lacks --resume abc-123: %v", got)
	}
	if slices.Contains(argv(""), "--resume") {
		t.Fatal("a fresh run must not resume")
	}
}

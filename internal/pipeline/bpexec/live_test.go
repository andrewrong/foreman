package bpexec

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestLiveClaudeResumeFromRestoredTranscript runs the real CLI twice: once to
// plant a fact, then, from a different working directory, resumed from the
// transcript that Capture saved and Restore placed under the new directory's
// encoded name (D-230). Skipped unless FOREMAN_TEST_CLAUDE names the binary.
// It uses haiku and tiny prompts, and the CLI's own login (the sandbox home
// has no credentials); the transcripts it leaves in the CLI's home are removed.
func TestLiveClaudeResumeFromRestoredTranscript(t *testing.T) {
	bin := os.Getenv("FOREMAN_TEST_CLAUDE")
	if bin == "" {
		t.Skip("FOREMAN_TEST_CLAUDE not set")
	}
	cli, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(cli, ".claude", "projects")
	cwd := func() string {
		d, err := os.MkdirTemp(testkit.ShortRoot(), "fmres")
		if err != nil {
			t.Fatal(err)
		}
		if d, err = filepath.EvalSymlinks(d); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			os.RemoveAll(d)
			os.RemoveAll(filepath.Join(projects, projectDir(d)))
		})
		return d
	}
	run := func(dir string, args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute) // hang-guard
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"-p", "--model", "haiku", "--max-turns", "2", "--output-format", "stream-json", "--verbose"}, args...)...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader("")
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("claude %v: %v\n%s", args, err, out.String())
		}
		return out.String()
	}

	dirA, dirB := cwd(), cwd()
	run1, run2 := t.TempDir(), t.TempDir()
	first := run(dirA, "The secret word is pineapple42. Reply with OK only.")
	writeFile(t, filepath.Join(run1, "stdout.log"), first)
	id := initSession(filepath.Join(run1, "stdout.log"))
	if id == "" {
		t.Fatalf("no session id in the first run's output:\n%s", first)
	}
	body, err := os.ReadFile(filepath.Join(projects, projectDir(dirA), id+".jsonl"))
	if err != nil {
		t.Fatalf("transcript not where the encoding says: %v", err)
	}
	writeFile(t, filepath.Join(run1, "home", ".claude", "projects", projectDir(dirA), id+".jsonl"), string(body))

	s := &Sessions{Dir: t.TempDir()}
	if err := s.Capture(run1, "R-live", "R-live-s1", "opus"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Restore(run2, "R-live", "R-live-s1", dirB, "opus"); !ok || err != nil {
		t.Fatalf("restore: %v %v", ok, err)
	}
	restored, err := os.ReadFile(filepath.Join(run2, "home", ".claude", "projects", projectDir(dirB), id+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(projects, projectDir(dirB), id+".jsonl"), string(restored)) // the CLI's own home stands in for the run's
	resume, _ := os.ReadFile(filepath.Join(run2, resumeFile))
	second := run(dirB, "--resume", string(resume), "What was the secret word? Reply with the word only.")
	if !strings.Contains(second, "pineapple42") || strings.Contains(second, "No conversation found") {
		t.Fatalf("resumed run did not recall the context:\n%s", second)
	}
}

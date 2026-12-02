package stages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// test:coder-context-includes-project-files (D-224 2): the session start of a
// coder renders the files named by coder.context_files into context.md under
// the project-rules heading; a big file is cut with its path, a missing one is
// skipped with a note, and the reviewer's context carries none of it.
func TestCoderContextIncludesProjectFiles(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".go-arch-lint.yml"), []byte("components:\n  cli: {in: cmd/**}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "big.md"), []byte(strings.Repeat("x", 20<<10)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Session{ContextFiles: []string{".go-arch-lint.yml", "big.md", "gone.yml", "../outside"}}
	job := func(role string) sched.SessionJob {
		return sched.SessionJob{RunID: "r1", StepID: "r/S1", Role: role, SessionRepo: repo, Brief: sched.Brief{Role: role, StepID: "r/S1", Goal: "g"}}
	}
	got := s.request(job(sched.RoleCoder)).Context
	for _, want := range []string{
		"## Project rules — read before creating packages or adding imports",
		"components:\n  cli: {in: cmd/**}",
		"cut after 8192 bytes; read the rest at big.md",
		"(gone.yml: skipped",
		"(../outside: skipped",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("coder context lacks %q:\n%.600s", want, got)
		}
	}
	if strings.Contains(got, strings.Repeat("x", 8193)) {
		t.Error("big.md was included beyond its cap")
	}
	if rev := s.request(job(sched.RoleReviewer)).Context; strings.Contains(rev, "Project rules") {
		t.Errorf("reviewer context carries project rules:\n%.600s", rev)
	}
}

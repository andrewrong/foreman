package stages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// test:author-context-has-test-command-and-rules (D-279): the author's
// context.md names the project's test command (the L0 commands the coder
// runs) and carries the project rules the coder gets; the reviewer gets
// neither, and the author is not handed the enforcing L0 script.
func TestAuthorContextHasTestCommandAndRules(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "RULES.md"), []byte("no new packages without a spec entry\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Session{ContextFiles: []string{"RULES.md"},
		L0: &stagecheck.ScriptRequest{Commands: [][]string{{"go", "vet", "./..."}, {"go", "test", "-count=1", "./..."}}}}
	job := func(role string) sched.SessionJob {
		return sched.SessionJob{RunID: "r1", StepID: "r/S1", Role: role, SessionRepo: repo, Brief: sched.Brief{Role: role, StepID: "r/S1", Goal: "g"}}
	}
	got := s.request(job(sched.RoleAuthor)).Context
	for _, want := range []string{
		"## Project test command",
		"go test -count=1 ./...",
		"go vet ./...",
		"## Project rules — read before creating packages or adding imports",
		"no new packages without a spec entry",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("author context lacks %q:\n%.800s", want, got)
		}
	}
	if rev := s.request(job(sched.RoleReviewer)).Context; strings.Contains(rev, "Project test command") || strings.Contains(rev, "Project rules") {
		t.Errorf("reviewer context carries the author's sections:\n%.600s", rev)
	}
	if s.l0ReadPaths(job(sched.RoleAuthor)) != nil {
		t.Error("the author is handed the coder's L0 script paths")
	}
}

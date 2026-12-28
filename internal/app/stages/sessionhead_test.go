package stages

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// test:check-refuses-head-off-requirement-branch (D-668), as R-optdesk-503
// left its session: the base checked out, the work cherry-picked onto it and
// the fix committed there, the requirement branch still at the old commit. The
// coder's L0 script says so, the check stage fails with both commits without
// running anything, and the sync before the next round leaves the session alone.
func TestCheckRefusesHeadOffRequirementBranch(t *testing.T) {
	e := newSyncEnv(t)
	repo := filepath.Join(filepath.Dir(e.dir), "sessions", "r1") // the daemon's layout
	if err := os.MkdirAll(filepath.Dir(repo), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.dir, repo); err != nil {
		t.Fatal(err)
	}
	line := func(args ...string) string {
		t.Helper()
		out, err := e.r.WithIdentity(e.w.Ident).Line(e.ctx, repo, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	commit := func(file string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		line("add", "-A")
		line("commit", "-q", "-m", file)
		return line("rev-parse", "HEAD")
	}
	base := line("rev-parse", "HEAD")
	tip := commit("broken.txt")
	line("checkout", "-q", "--detach", base)
	line("cherry-pick", "--allow-empty", tip)
	head := commit("fix.txt")
	remedy := "git branch -f " + syncBranch + " HEAD && git switch " + syncBranch

	runDir, inv := t.TempDir(), api.Invocation{}
	session := Session{L0: &stagecheck.ScriptRequest{Commands: [][]string{{"true"}}}, L0Bin: "/unused/foreman"}
	session.withL0Script(e.ctx, sched.SessionJob{Role: sched.RoleCoder, RunDir: runDir, SessionRepo: repo}, &inv)
	var out bytes.Buffer
	code := stagecheck.RunL0Script(e.ctx, filepath.Join(runDir, stagecheck.L0PlanFile), &out)
	if code != 1 || !strings.Contains(out.String(), head) || !strings.Contains(out.String(), tip) || !strings.Contains(out.String(), remedy) {
		t.Errorf("L0 script exit %d:\n%s", code, out.String())
	}

	checkDir := t.TempDir()
	ev, err := Check{Integ: e.w.Integ, Mirror: e.w.Mirror}.Run(e.ctx,
		sched.CheckJob{RunID: "r1", StepID: "r1/S1", SessionRepo: repo, SessionBranch: syncBranch, RunDir: checkDir})
	if err != nil || ev.Name != model.EventCheckFail || ev.Head != tip {
		t.Fatalf("event %+v err %v, want check_fail", ev, err)
	}
	for _, s := range []string{head, tip, remedy} {
		if !strings.Contains(ev.LogTail, s) {
			t.Errorf("the coder's feedback misses %q:\n%s", s, ev.LogTail)
		}
	}
	if _, err := os.Stat(filepath.Join(checkDir, "l0")); !os.IsNotExist(err) {
		t.Errorf("the stale branch was checked out: %v", err)
	}

	e.commit("main", "prereq.txt", "merged since the session was cut")
	if err := e.w.SyncBase(e.ctx, "r1", repo, syncBranch); err == nil || !strings.Contains(err.Error(), head) {
		t.Errorf("SyncBase = %v, want the head refused", err)
	}
	if got := line("rev-parse", "HEAD"); got != head {
		t.Errorf("the session was replaced: HEAD %s, want %s", got, head)
	}
}

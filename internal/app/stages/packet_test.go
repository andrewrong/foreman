package stages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:workspace-packet-reports-uncovered-items (D-294): the real workspace reads the
// requirement branch's history and reports the items no added covers test names.
func TestWorkspacePacketReportsUncoveredItems(t *testing.T) {
	ctx := context.Background()
	w := packetWorkspace(t, "sum_test.go", "package sum\n\nimport \"testing\"\n\n// covers: A1\nfunc TestSum(t *testing.T) {}\n")
	p := w.Packet(ctx, sched.DiffSpec{StepID: "R-p-1/S1", Branch: "foreman/R-p-1", Items: []string{"A1", "A2"}})
	if strings.Join(p.Uncovered, ",") != "A2" {
		t.Errorf("uncovered = %v (diff %q); want [A2]", p.Uncovered, p.Diff)
	}
}

// test:workspace-packet-lists-guarded-files (D-555): the real workspace names the
// changed files a guardrail glob matches, and only those.
func TestWorkspacePacketListsGuardedFiles(t *testing.T) {
	ctx := context.Background()
	w := packetWorkspace(t, ".github/workflows/ci.yml", "on: push\n")
	w.Guardrails = []model.Guardrail{{ID: "G-05", Glob: ".github/**"}, {ID: "G-10", Glob: ".privguard*"}}
	p := w.Packet(ctx, sched.DiffSpec{StepID: "R-p-1/S1", Branch: "foreman/R-p-1"})
	if strings.Join(p.Guarded, ",") != ".github/workflows/ci.yml" {
		t.Errorf("guarded = %v; want [.github/workflows/ci.yml]", p.Guarded)
	}
	w.Guardrails = []model.Guardrail{{ID: "G-10", Glob: ".privguard*"}}
	if p := w.Packet(ctx, sched.DiffSpec{StepID: "R-p-1/S1", Branch: "foreman/R-p-1"}); len(p.Guarded) != 0 {
		t.Errorf("guarded = %v with no matching guardrail; want none", p.Guarded)
	}
}

// packetWorkspace seeds a remote with a seed commit on main and one commit adding
// file on foreman/R-p-1, and returns a Workspace over it.
func packetWorkspace(t *testing.T, file, content string) Workspace {
	t.Helper()
	ctx := context.Background()
	r, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "home"),
		Clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		if _, err := r.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	run("", "init", "--bare", "-b", "main", remote)
	run(work, "init", "-b", "main")
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		run(work, "add", "-A")
		run(work, "commit", "-m", file)
	}
	write("seed.txt", "seed")
	run(work, "push", remote, "HEAD:refs/heads/main")
	run(work, "checkout", "-b", "feat")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(work, file)), 0o700); err != nil {
		t.Fatal(err)
	}
	write(file, content)
	run(work, "push", remote, "HEAD:refs/heads/foreman/R-p-1")
	m, err := session.CloneMirror(ctx, r, session.MirrorDir(r.Home(), "p"), remote)
	if err != nil {
		t.Fatal(err)
	}
	integ, err := integrate.Init(ctx, r, m, filepath.Join(t.TempDir(), "integ"), git.Identity{Name: "foreman", Email: "foreman@users.noreply.example"})
	if err != nil {
		t.Fatal(err)
	}
	run(integ.Path, "fetch", remote, "foreman/R-p-1:refs/heads/foreman/R-p-1")
	return Workspace{Git: r, Mirror: m, Integ: integ}
}

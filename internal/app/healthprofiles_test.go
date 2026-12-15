package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// healthLangsRepo is a project with a go root and a python root under pyside/,
// the shape of the project whose pytest run fails inside the sandbox.
func healthLangsRepo() map[string]string {
	return map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n", "a.go": "package x\n",
		"pyside/pyproject.toml": "[project]\nname = \"p\"\n", "pyside/uv.lock": "version = 1\n", "pyside/a.py": "x = 1\n"}
}

func sh(script string) *[][]string { return &[][]string{{"sh", "-c", script}} }

// composeHealthLangs composes project p in home with the embedded language
// profiles and the given commands: go and python are replaced by commands that
// need no toolchain (what they print is what the verdict is made of), and the
// project's [[ci]] l0 is a command that records that it ran.
func composeHealthLangs(t *testing.T, home, remote string, python *[][]string) (*App, *Project, string, string) {
	t.Helper()
	hub := newWorkflowHub(t)
	hub.set("secrets.yml", scanWorkflow)
	langs, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	ok := &[][]string{{"true"}}
	cfg := Config{Home: home, Project: "p", Repo: ops.Repo{Owner: "acme", Name: "widgets"},
		Remote:     remote,
		GitHubBase: hub.srv.URL, GitHubToken: "test-token", Clock: clock.NewFake(time.Unix(1_800_000_000, 0)), Harness: "scripted",
		Models:     map[string]string{},
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Path:       wsgit.SystemPath(), Ledger: ledger.New(), L0: [][]string{{"true"}}, Profiles: langs,
		Profile: map[string]model.ProfileOverride{
			"go":              {L0: ok, Full: ok},
			"python":          {L0: python, Full: python},
			model.ProjectWide: {L0: sh("echo ci-l0-ran")},
		}}
	a, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	p := a.Projects[0]
	head, err := p.Mirror.BranchSHA(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := stagecheck.HealthRunDir(home, "p", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return a, p, head, dir
}

// A failing python root in the health check: what closes the project's code
// gate and what leaves it open (D-105 1), and how a changed setting lifts it
// again (D-104 ②). The same verdict is made by the real Compose wiring, the
// real launcher and the real sandbox; pytest itself is stood in for by a shell
// command printing the failure, because the point is the verdict of its log.
func TestHealthPythonFailureClassDecidesTheGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := shortHome(t)
	eperm := sh("echo 'PermissionError: [Errno 1] Operation not permitted: /tmp/x'; exit 1")
	remote := seedRemoteFiles(t, shortHome(t), healthLangsRepo())
	a1, p, head, dir := composeHealthLangs(t, home, remote, eperm)
	rec, err := p.health.Check(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	if rec.OK || !rec.Env || p.health.Open() {
		t.Fatalf("a python log with an EPERM line: ok=%v env=%v open=%v, want an environment failure that closes the gate", rec.OK, rec.Env, p.health.Open())
	}
	if got := strings.Join(rec.Command, " "); !strings.HasPrefix(got, "sh -c echo 'PermissionError") {
		t.Errorf("failed command %q, want the python command", got)
	}
	log, _ := os.ReadFile(filepath.Join(dir, stagecheck.L0LogFile))
	for _, want := range []string{"# l0 go .: whole project", "# l0 python pyside: whole project", "(pyside) sh -c"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("l0.log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(string(log), "ci-l0-ran") {
		t.Error("the [[ci]] l0 ran after a failing language command: the first failure ends the check")
	}
	if _, due, _ := p.health.Due(ctx); due {
		t.Error("a failed head with unchanged settings is checked again at once")
	}

	// The same head under other settings (here: the python command passes) is
	// due at once, and its pass opens the gate.
	a1.Close() // the restart: one daemon owns a home
	_, p2, head2, dir2 := composeHealthLangs(t, home, remote, sh("echo 'pytest: 3 passed'"))
	if p2.health.Config == p.health.Config {
		t.Fatal("a changed [profile.python] left the health config as it was")
	}
	if err := p2.health.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if p2.health.Open() {
		t.Fatal("the persisted environment failure did not close the gate after a restart")
	}
	sha, due, err := p2.health.Due(ctx)
	if err != nil || !due || sha != head2 {
		t.Fatalf("due=%v sha=%q err=%v, want a check of %s under the changed settings", due, sha, err, head2)
	}
	rec, err = p2.health.Check(ctx, sha)
	if err != nil || !rec.OK || !p2.health.Open() {
		t.Fatalf("recheck: %+v err %v open %v, want ok and an open gate", rec, err, p2.health.Open())
	}
	log, _ = os.ReadFile(filepath.Join(dir2, stagecheck.L0LogFile))
	if !strings.Contains(string(log), "ci-l0-ran") {
		t.Errorf("the [[ci]] l0 did not run in a passing check:\n%s", log)
	}

	// A python failure whose log names no sandbox denial is the project's own:
	// the gate stays open, nothing is repaired (pytest output has no go test
	// failures to name), and the record says what failed.
	own := sh("echo 'FAILED tests/test_a.py::test_x - AssertionError'; exit 1")
	_, p3, head3, _ := composeHealthLangs(t, shortHome(t), seedRemoteFiles(t, shortHome(t), healthLangsRepo()), own)
	rec, err = p3.health.Check(ctx, head3)
	if err != nil || rec.OK || rec.Env || !p3.health.Open() {
		t.Fatalf("own failure: %+v err %v open %v, want a failure that leaves the gate open", rec, err, p3.health.Open())
	}
	if !strings.Contains(rec.LogTail, "test_x") {
		t.Errorf("log tail %q lacks the failing test", rec.LogTail)
	}
}

package check

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
	"github.com/andrewrong/privguard"
)

const goMod = "module example.test/sum\n\ngo 1.21\n"

func sumGo(body string) string {
	return "package sum\n\nfunc Sum(a, b int) int { return " + body + " }\n"
}

const sumTest = `package sum

import "testing"

func TestSum(t *testing.T) {
	t.Parallel()
	if Sum(1, 2) != 3 {
		t.Fatal("Sum(1, 2) != 3")
	}
}
`

type world struct {
	t     *testing.T
	root  string
	git   *wsgit.Runner
	sess  *session.Repo
	integ *integrate.Dir
	env   Env
}

func newWorld(t *testing.T) *world { return newWorldExec(t, nil) }

func newWorldExec(t *testing.T, ex wsgit.ExecFunc) *world { return newWorldSeeded(t, ex, nil) }

// newWorldSeeded is newWorldExec whose default branch already has the files.
func newWorldSeeded(t *testing.T, ex wsgit.ExecFunc, seed map[string]string) *world {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	root := testkit.ShortDir(t, "fm")
	testkit.CopyTemplate(t, os.Getenv(fixturesEnv), fmt.Sprint(seed), root, func(t testing.TB, root string) { buildRepos(t, root, seed) })
	gr := seedRunner(t, root, ex)
	m := session.OpenMirror(gr, session.MirrorDir(gr.Home(), "p"))
	integ, err := integrate.Open(context.Background(), gr, m, filepath.Join(root, "integ"), integIdentity())
	if err != nil {
		t.Fatal(err)
	}
	sess := &session.Repo{Dir: filepath.Join(root, "sess"), Branch: "foreman/r1"}
	testkit.Mkdir(t, filepath.Join(root, "db"))
	// The short TMPDIRs of the world's runs go with the world.
	t.Cleanup(func() {
		for _, id := range []string{"r1", "r2"} {
			if d, err := launch.ShortTmpPath(id, filepath.Join(root, "runs", id)); err == nil {
				os.RemoveAll(d)
			}
		}
	})
	w := &world{t: t, root: root, git: gr, sess: sess, integ: integ, env: Env{Integ: integ, Gate: privguard.PushGate{TermsPath: filepath.Join(root, "sensitive-terms.txt")},
		Launcher: launch.Launcher{PassThrough: true},
		// integrate/ stays denyWrite, as in the deployed policy.
		Policy: policy.Inputs{DenyWrite: []string{filepath.Join(root, "db"), integ.Path},
			Path:       filepath.Dir(goBin) + ":" + wsgit.SystemPath(),
			SessionGit: policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"}}}}
	// As deployed (internal/app/wire.go); the shared cache is warmed with the same flags,
	// so -trimpath lets every world hit the compiled fixture instead of rebuilding it.
	w.env.Policy.GoFlags = policy.DefaultGoFlags
	if c := os.Getenv(sharedCacheEnv); c != "" {
		w.env.Policy.CacheRoot = c
	}
	return w
}

func seedRunner(t testing.TB, root string, ex wsgit.ExecFunc) *wsgit.Runner {
	t.Helper()
	gr, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "gh"), Clock: clock.NewFake(time.Unix(1_800_000_000, 0)),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}, Exec: counted(t, ex)})
	if err != nil {
		t.Fatal(err)
	}
	return gr
}

// buildRepos makes the remote (its default branch holds the seed files), the
// mirror, the integration checkout and the session repository of a world.
func buildRepos(t testing.TB, root string, seed map[string]string) {
	t.Helper()
	ctx := context.Background()
	gr := seedRunner(t, root, nil)
	must := func(_ string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	testkit.Mkdir(t, work)
	must(gr.Run(ctx, "", "init", "--bare", "-b", "main", remote))
	must(gr.Run(ctx, work, "init", "-b", "main"))
	testkit.WriteFile(t, filepath.Join(work, "go.mod"), goMod)
	testkit.WriteFiles(t, work, seed)
	must(gr.Run(ctx, work, "add", "-A"))
	must(gr.Run(ctx, work, "commit", "-m", "seed"))
	must(gr.Run(ctx, work, "push", remote, "HEAD:refs/heads/main"))
	m, err := session.CloneMirror(ctx, gr, session.MirrorDir(gr.Home(), "p"), remote)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := integrate.Init(ctx, gr, m, filepath.Join(root, "integ"), integIdentity()); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Create(ctx, gr, m, filepath.Join(root, "sess"), session.Spec{ReqID: "r1", BaseBranch: "main",
		Identity: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"}}); err != nil {
		t.Fatal(err)
	}
}

// commit stands in for the coder.
func (w *world) commit(files map[string]string) {
	w.t.Helper()
	w.commitMsg("coder", files)
}

// commitMsg is commit with the given commit message.
func (w *world) commitMsg(msg string, files map[string]string) {
	w.t.Helper()
	ctx := context.Background()
	for name, body := range files {
		testkit.WriteFile(w.t, filepath.Join(w.sess.Dir, name), body)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", msg}} {
		if _, err := w.git.Run(ctx, w.sess.Dir, args...); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) req() Request {
	return Request{RunID: "r1", StepID: "r1/S1", SessionRepo: w.sess.Dir, SessionBranch: w.sess.Branch,
		RunDir: filepath.Join(w.root, "runs", "r1"), Commands: [][]string{{"go", "test", "./..."}}}
}

// L0 runs a real command on the fetched head in the integration checkout:
// a passing head gives check_pass; a broken one gives check_fail with the
// failing test and a log tail (same RunDir twice keeps the Go cache warm).
func TestCheckStageRunsL0OnFetchedHead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	good, _ := w.git.Line(ctx, w.sess.Dir, "rev-parse", "HEAD")
	ev, err := Run(ctx, w.env, w.req())
	if err != nil || ev.Name != model.EventCheckPass || ev.Head != good {
		t.Fatalf("event %+v err %v (want pass at %s)", ev, err, good)
	}
	// L0 ran on its own checkout at the fetched head, not in the integration directory.
	if got, _ := w.git.Line(ctx, filepath.Join(w.req().RunDir, "l0"), "rev-parse", "HEAD"); got != good {
		t.Errorf("l0 HEAD %s, want %s", got, good)
	}

	w.commit(map[string]string{"sum.go": sumGo("a - b")})
	ev = checkWant(t, w.env, w.req(), model.EventCheckFail)
	if len(ev.FailingTests) != 1 || ev.FailingTests[0] != "TestSum" {
		t.Errorf("failing tests %q", ev.FailingTests)
	}
	if !strings.Contains(ev.LogTail, "Sum(1, 2) != 3") || strings.Count(ev.LogTail, "\n") >= MaxLogLines {
		t.Errorf("log tail %q", ev.LogTail)
	}
}

func TestCheckStageInfraWhenCommandCannotStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	r := w.req()
	r.Commands = [][]string{{filepath.Join(w.root, "no-such-binary")}}
	checkWant(t, w.env, r, model.EventInfra)
}

// The L0 log is redacted before the failing tests and the tail are taken.
func TestCheckStageRedactsLog(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	failing := `package sum

import "testing"

func TestLeak(t *testing.T) { t.Fatal("cannot open /Us" + "ers/zed/work and mail zed" + "@corp." + "io") }
`
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": failing})
	ev := checkWant(t, w.env, w.req(), model.EventCheckFail)
	if strings.Contains(ev.LogTail, "zed") || !strings.Contains(ev.LogTail, "[redacted:abs-path]") ||
		!strings.Contains(ev.LogTail, "[redacted:email]") {
		t.Errorf("log tail not redacted: %q", ev.LogTail)
	}
}

func TestLogTailLimits(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 0; i < 300; i++ {
		b.WriteString(strings.Repeat("x", 100) + "\n")
	}
	got := logTail(b.String())
	if len(got) > MaxLogBytes || strings.Count(got, "\n")+1 > MaxLogLines {
		t.Errorf("tail is %d bytes, %d lines", len(got), strings.Count(got, "\n")+1)
	}
}

// checkRun is Run for a check that must reach a verdict.
func checkRun(t *testing.T, env Env, r Request) model.Event {
	t.Helper()
	ev, err := Run(context.Background(), env, r)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

// checkWant is checkRun for a check that must end in the event want.
func checkWant(t *testing.T, env Env, r Request, want string) model.Event {
	t.Helper()
	ev := checkRun(t, env, r)
	if ev.Name != want {
		t.Fatalf("event %+v, want %s", ev, want)
	}
	return ev
}

// fixturesEnv names the directory TestMain makes for the repository templates
// and the git tally (D-696). gitCeiling bounds the git processes started
// through the worlds' runners; raise it only for new cases.
const (
	fixturesEnv = "FOREMAN_TEST_CHECK_FIXTURES"
	gitCeiling  = 4900
)

// counted is ex (git itself when nil) with every start recorded.
func counted(t testing.TB, ex wsgit.ExecFunc) wsgit.ExecFunc {
	t.Helper()
	if ex == nil {
		ex = wsgit.OSExec
	}
	count := testkit.Tally(t, os.Getenv(fixturesEnv))
	return func(ctx context.Context, c wsgit.Command) (wsgit.Result, error) {
		count()
		return ex(ctx, c)
	}
}

// runCounted runs the tests with a fixtures directory and holds them to the
// git ceiling.
func runCounted(run func() int) int {
	dir, err := os.MkdirTemp(testkit.ShortRoot(), "tpl")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	os.Setenv(fixturesEnv, dir)
	return testkit.OverCeiling(run(), dir, gitCeiling)
}

func integIdentity() wsgit.Identity {
	return wsgit.Identity{Name: "foreman", Email: "foreman@users.noreply.example"}
}

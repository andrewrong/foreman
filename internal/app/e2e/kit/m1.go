package kit

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/app"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

func Main(m *testing.M) {
	quietRaceHelper()        // before the helpers below take over
	launch.MaybeRunSession() // ... and as the session launcher
	// ... and as the session's foreman, whose git hooks (D-704) have their own
	// test in cmd/foreman; running the whole setup per commit would hang them.
	// It inherits the scripted child's environment, so this comes first: a hook
	// that replayed the script would recurse.
	if len(os.Args) > 1 && os.Args[1] == leaks.HookFlag {
		// Replace the image: a -race binary sleeps a second in its own exit, and
		// every commit of a scripted coder runs two hooks.
		_ = syscall.Exec("/usr/bin/true", []string{"true"}, nil)
		os.Exit(0)
	}
	// ... and as the "foreman l0 run" of a coder session's L0 script (D-222).
	if len(os.Args) > 3 && os.Args[1] == "l0" && os.Args[2] == "run" {
		os.Exit(stagecheck.RunL0Script(context.Background(), os.Args[3], os.Stdout))
	}
	scripted.MaybeRunChild() // the test binary doubles as the scripted model process
	root := WarmSeed()
	if root != "" {
		os.Setenv(WarmSeedEnv, root)
	}
	raiseParallel(4)
	pinFixtureRoot()
	// every composed daemon starts from one migrated copy of the databases, not three migrations each
	code := sqlite.WithTemplate(func() int { return launch.RunTrackingShortTmp(m.Run) }) // the Runs' short TMPDIRs live in the tmp root: remove them (D-569)
	if root != "" {
		if err := shorttmp.RemoveAll(root); err != nil { // D-601: read-only module trees
			fmt.Fprintln(os.Stderr, "kit: warm seed not removed:", err)
		}
	}
	os.Exit(code)
}

// raiseParallel lifts -test.parallel to n when it is still at its default
// (GOMAXPROCS): a scenario test spends its time waiting for the git, go test and
// session child processes it starts, not on the test process's own CPU, so two
// at a time leave the machine idle (the e2e package is a C-06 budget case).
func raiseParallel(n int) {
	f := flag.Lookup("test.parallel")
	if f == nil || f.Value.String() != strconv.Itoa(runtime.GOMAXPROCS(0)) {
		return
	}
	if runtime.GOMAXPROCS(0) < n {
		_ = f.Value.Set(strconv.Itoa(n))
	}
}

const (
	ReqID  = "R-m1"
	Step1  = ReqID + "/S1"
	Step2  = ReqID + "/S2"
	GoMod  = "module example.test/sum\n\ngo 1.21\n"
	SumGo  = "package sum\n\nfunc Sum(a, b int) int { return a + b }\n"
	SumTst = "package sum\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\t// covers: A1\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"bad Sum\")\n\t}\n}\n"
)

// Fixture is a project: a bare local "remote" with a tiny Go module, a short
// FOREMAN_HOME and the scripted model scripts.
type Fixture struct {
	T       *testing.T
	Home    string
	Remote  string
	Git     *wsgit.Runner
	Scripts map[api.Role]string
	GoBin   string
	Work    string // the seed working tree: pushes to main come from here
	// Target is the project's target_branch (D-205); empty: main, the default.
	Target string
	// Main is the fake main window every Config of the fixture carries.
	Main *FakeMainWindow
}

// reportsClean is the secret scanner of the cases that are not about the gate.
type reportsClean struct{}

func (reportsClean) Scan(context.Context, string, string, string, string) ([]privguard.Finding, error) {
	return nil, nil
}

func (f *Fixture) Must(_ string, err error) {
	f.T.Helper()
	if err != nil {
		f.T.Fatal(err)
	}
}

func (f *Fixture) RemoteSHA(ref string) string {
	f.T.Helper()
	out, err := f.Git.Line(context.Background(), f.Remote, "rev-parse", ref)
	if err != nil {
		f.T.Fatal(err)
	}
	return out
}

func (f *Fixture) Config(clk clock.Clock, ghURL string, on func(string, state.Event, state.Outcome)) app.Config {
	// The privacy gate passes nothing without a word in the global list (D-708).
	list := app.TermsPath(f.Home)
	if err := os.MkdirAll(filepath.Dir(list), 0o700); err != nil {
		f.T.Fatal(err)
	}
	if err := os.WriteFile(list, []byte("# fixture\nfixtureownerword\n"), 0o600); err != nil {
		f.T.Fatal(err)
	}
	SeedWarmCache(f.T, f.Home, "p", f.RemoteSHA("refs/heads/"+f.TargetName()))
	// The daemon gets a tmp root of its own: never the shared one a ship gate
	// exports as FOREMAN_TMP_ROOT, whose Go cache and Run TMPDIRs its sweeps trim (D-599).
	tmp := ownTmpRoot(f.T)
	return app.Config{
		TmpRoot: tmp,
		Home:    f.Home, Project: "p", Remote: f.Remote, Repo: ops.Repo{Owner: "acme", Name: "widgets"},
		TargetBranch: f.Target, GitHubBase: ghURL, GitHubToken: "test-token", Clock: clk, Harness: "scripted",
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Models:     map[string]string{"coder": "scripted", "reviewer": "scripted"},
		Scripts:    f.Scripts, Path: filepath.Dir(f.GoBin) + ":" + wsgit.SystemPath(),
		L0:     [][]string{{f.GoBin, "test", "-count=1", "-vet=off", "./..."}},
		Ledger: ledger.New(), OnTransition: on, Constitution: "C-01: only Transition writes state.",
		MainWindow: f.Main.Window(),
		// Only the cases that prove the gate start the real gitleaks (nil).
		Leaks:      reportsClean{},
		SpawnCheck: func(f func()) { f() }, // inline: a Tick that starts the L0 run also ends it (D-202)
	}
}

// fixtureRootEnv names the directory fixtures are made in. Main pins it before
// any test composes a daemon: Compose writes its tmp root into the process
// environment (D-499), where a later fixture would otherwise find it. (An
// environment variable, not a package variable: MD-13.)
const fixtureRootEnv = "FOREMAN_TEST_FIXTURE_ROOT"

func pinFixtureRoot() { os.Setenv(fixtureRootEnv, shorttmp.TestRoot()) }

func NewFixture(t *testing.T) *Fixture {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	// t.TempDir is too long on macOS for the 70-byte RunTmp limit.
	root, err := os.MkdirTemp(cmp.Or(os.Getenv(fixtureRootEnv), shorttmp.TestRoot()), "fm")
	if err != nil {
		t.Fatal(err)
	}
	// Resolved, as the warm-up and the sandbox report paths (/tmp is a link on macOS).
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := shorttmp.RemoveAll(root); err != nil { // D-601: read-only module trees
			t.Errorf("fixture dir %s not removed: %v", root, err)
		}
	})
	ctx := context.Background()
	gr, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "seedhome"),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	f := &Fixture{T: t, Home: filepath.Join(root, "home"), Remote: filepath.Join(root, "remote.git"), Git: gr,
		Scripts: map[api.Role]string{}, GoBin: goBin, Main: &FakeMainWindow{}}
	work := filepath.Join(root, "work")
	f.Work = work
	for _, d := range []string{work, f.Home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.Must(gr.Run(ctx, "", "init", "--bare", "-b", "main", f.Remote))
	f.Must(gr.Run(ctx, work, "init", "-b", "main"))
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte(GoMod), 0o600); err != nil {
		t.Fatal(err)
	}
	f.Must(gr.Run(ctx, work, "add", "-A"))
	f.Must(gr.Run(ctx, work, "commit", "-m", "seed"))
	f.Must(gr.Run(ctx, work, "push", f.Remote, "HEAD:refs/heads/main"))

	coder := scripted.Script{Actions: append(append([]scripted.Action{{Say: "implementing Sum"}}, TestFirst("implement Sum", OkFiles())...), []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		{Finish: &scripted.Finish{Turns: 3, Input: 1000, Output: 200, Text: "done"}},
	}...)}
	reviewer := scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"reviewer",` +
			`"status":"ok","verdict":"approve","findings":[]}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 500, Output: 50, Text: "approved"}},
	}}
	for role, s := range map[api.Role]scripted.Script{api.RoleCoder: coder, api.RoleReviewer: reviewer} {
		raw, _ := json.Marshal(s)
		p := filepath.Join(root, string(role)+".json")
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		f.Scripts[role] = p
	}
	return f
}

// Seed inserts the fast-lane requirement: size s, one build step and its
// integrate step.
func Seed(t *testing.T, app *app.App, clk clock.Clock) { SeedReq(t, app, clk, ReqID) }

// SeedReq inserts one submitted blueprint requirement (D-260); the blueprint
// machine drives it from drafted, so it has no steps.
func SeedReq(t *testing.T, app *app.App, clk clock.Clock, id string) {
	t.Helper()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(context.Background(), app.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
}

func Query(t *testing.T, app *app.App, q string, dst ...any) {
	t.Helper()
	err := app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q).Scan(dst...) })
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// ContainsInOrder reports whether want is a subsequence of rows.
func ContainsInOrder(rows, want []string) bool {
	pos := 0
	for _, r := range rows {
		if pos < len(want) && r == want[pos] {
			pos++
		}
	}
	return pos == len(want)
}

// ownTmpRoot is the tmp root of every test daemon: a short directory under /tmp
// (a Run's short TMPDIR name leaves little room), shared by the tests like /tmp
// itself was, never removed (Compose makes it the process's tmp root, so removing
// it would leave the environment naming a missing directory) and never the
// shared root a ship gate exports.
func ownTmpRoot(t *testing.T) string {
	t.Helper()
	const dir = "/tmp/fe2e"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

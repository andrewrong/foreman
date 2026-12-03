package kit

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/app"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

func Main(m *testing.M) {
	launch.MaybeRunSession() // ... and as the session launcher
	scripted.MaybeRunChild() // the test binary doubles as the scripted model process
	root := WarmSeed()
	if root != "" {
		os.Setenv(WarmSeedEnv, root)
	}
	code := m.Run()
	if root != "" {
		os.RemoveAll(root)
	}
	os.Exit(code)
}

const (
	ReqID  = "R-m1"
	Step1  = ReqID + "/S1"
	Step2  = ReqID + "/S2"
	GoMod  = "module example.test/sum\n\ngo 1.21\n"
	SumGo  = "package sum\n\nfunc Sum(a, b int) int { return a + b }\n"
	SumTst = "package sum\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n\tif Sum(1, 2) != 3 {\n\t\tt.Fatal(\"bad Sum\")\n\t}\n}\n"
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
	SeedWarmCache(f.T, f.Home, "p", f.RemoteSHA("refs/heads/"+f.TargetName()))
	return app.Config{
		SkipLegacyGuard: true, // the legacy-runtime tests restart with live legacy rows; removed with them
		Home:            f.Home, Project: "p", Remote: f.Remote, Repo: ops.Repo{Owner: "acme", Name: "widgets"},
		TargetBranch: f.Target, GitHubBase: ghURL, GitHubToken: "test-token", Clock: clk, Harness: "scripted",
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Models:     map[string]string{"coder": "scripted", "reviewer": "scripted"},
		Scripts:    f.Scripts, Path: filepath.Dir(f.GoBin) + ":" + wsgit.SystemPath(),
		L0:     [][]string{{f.GoBin, "test", "-count=1", "./..."}},
		Ledger: ledger.New(), OnTransition: on, Constitution: "C-01: only Transition writes state.",
		SpawnCheck: func(f func()) { f() }, // inline: a Tick that starts the L0 run also ends it (D-202)
	}
}

func NewFixture(t *testing.T) *Fixture {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	// t.TempDir is too long on macOS for the 70-byte RunTmp limit.
	root, err := os.MkdirTemp("/tmp", "fm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	ctx := context.Background()
	gr, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "seedhome"),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	f := &Fixture{T: t, Home: filepath.Join(root, "home"), Remote: filepath.Join(root, "remote.git"), Git: gr,
		Scripts: map[api.Role]string{}, GoBin: goBin}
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

	coder := scripted.Script{Actions: []scripted.Action{
		{Say: "implementing Sum"},
		{Write: &scripted.Write{Path: "sum.go", Content: SumGo}},
		{Write: &scripted.Write{Path: "sum_test.go", Content: SumTst}},
		{Git: []string{"add", "-A"}},
		{Git: []string{"commit", "-q", "-m", "implement Sum"}},
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder","status":"ok","commits":["{{HEAD}}"],` +
			`"acceptance":[{"id":"A1","result":"pass","evidence":"go test"}]}`}},
		{Finish: &scripted.Finish{Turns: 3, Input: 1000, Output: 200, Text: "done"}},
	}}
	reviewer := scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"reviewer",` +
			`"status":"ok","verdict":"approve","findings":[]}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 500, Output: 50, Text: "approved"}},
	}}
	author := AuthorCommits("tests for Sum", map[string]string{"sum_test.go": SumTst}) // the test plan stage runs first (D-247)
	for role, s := range map[api.Role]scripted.Script{api.RoleCoder: coder, api.RoleReviewer: reviewer, api.RoleAuthor: author} {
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

// SeedTwo inserts the fast-lane requirement R-m1 and a second one, R-m2, behind it (one merge
// slot, so R-m2 waits for R-m1 at the merge).
func SeedTwo(t *testing.T, app *app.App, clk clock.Clock) {
	t.Helper()
	SeedReq(t, app, clk, ReqID)
	SeedReq(t, app, clk, "R-m2")
}

// SeedReq inserts one fast-lane requirement with its build and integrate step.
func SeedReq(t *testing.T, app *app.App, clk clock.Clock, id string) {
	t.Helper()
	ctx := context.Background()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, app.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	for _, s := range []model.Step{
		{ReqID: id, Type: model.StepBuild, Goal: "implement Sum", Acceptance: []string{"A1"}, Touches: []string{"root"}},
		{ReqID: id, Type: model.StepIntegrate, Goal: "integrate " + id, Acceptance: []string{"A1"}, Touches: []string{"root"},
			DependsOn: []string{id + "/S1"}},
	} {
		if err := state.InsertStep(ctx, app.Stores.Work, clk, s); err != nil {
			t.Fatal(err)
		}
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

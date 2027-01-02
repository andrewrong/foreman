package shipcmd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/shipcmd"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy/webbuild"
	"github.com/andrewrong/foreman/internal/testkit"
)

// shipEnv is a complete foreman ship setup: a work repository whose origin is
// a bare repository, a FOREMAN_HOME with config and a keeper layout, a fake
// GitHub (CI runs) and a fake service health endpoint that plays the keeper.
type shipEnv struct {
	t          *testing.T
	home, repo string
	remote     string
	deployReqs int // inbox entries seen when the service was probed
	clk        *clock.Fake
	// now dates the CI runs the fake GitHub reports.
	now     func() time.Time
	webLags bool // foreman-web never switches to the pushed release (D-498)
	// actions, when set, answers every GitHub request instead of the passing run.
	actions http.HandlerFunc
}

// switchTo makes the release of the pushed commit current for a service, the
// way the keeper does once it has deployed.
func (e *shipEnv) switchTo(service string) {
	sha := e.git(e.remote, "rev-parse", "dev/v1")
	cur := filepath.Join(e.home, "services", service, "current")
	_ = os.MkdirAll(filepath.Dir(cur), 0o700)
	_ = os.Remove(cur)
	_ = os.Symlink(filepath.Join("releases", sha), cur)
}

func (e *shipEnv) git(dir string, args ...string) string {
	e.t.Helper()
	return testkit.Git(e.t, dir, args...)
}

func (e *shipEnv) write(dir, rel, body string) {
	e.t.Helper()
	p := filepath.Join(dir, rel)
	testkit.WriteFileMode(e.t, p, body, 0o644)
}

// TestMain keeps the ships under test out of this machine's CPU budget: a wait
// there moves a fake clock past ci_timeout.
func TestMain(m *testing.M) {
	if err := os.Setenv("FOREMAN_CPU_OFF", "1"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func newShipEnv(t *testing.T) *shipEnv { return newShipEnvWith(t, "") }

// newShipEnvWith adds extra lines to the [ship] table of runtime.toml.
func newShipEnvWith(t *testing.T, extraShip string) *shipEnv {
	return newShipEnvFull(t, extraShip, "1m", false)
}

// newShipEnvFull also sets verify_timeout and whether foreman-web lags.
func newShipEnvFull(t *testing.T, extraShip, verify string, webLags bool) *shipEnv {
	t.Helper()
	base := clitest.ShortHome(t)
	e := &shipEnv{t: t, webLags: webLags, home: clitest.ShortHome(t), repo: filepath.Join(base, "work"), remote: filepath.Join(base, "remote.git")}
	e.git(base, "init", "-q", "--bare", "-b", "dev/v1", e.remote)
	e.git(base, "init", "-q", "-b", "dev/v1", e.repo)
	e.git(e.repo, "config", "user.name", "t")
	e.git(e.repo, "config", "user.email", "t@users.noreply.example")
	e.git(e.repo, "remote", "add", "origin", e.remote)
	e.write(e.repo, "go.mod", "module example.com/t\n\ngo 1.21\n")
	e.write(e.repo, ".gitignore", ".local/\n")
	e.write(e.repo, "tools/testtrace.rb", "# stand-in for the repository's test index generator\nputs \"specs=0 uncovered=0\"\n")
	e.write(e.repo, "a/a.go", "package a\n\nfunc A() int { return 1 }\n")
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", "base")
	e.git(e.repo, "push", "-q", "origin", "dev/v1")
	e.git(e.repo, "checkout", "-q", "-b", "task/feature")
	e.write(e.repo, "a/b.go", "package a\n\nfunc B() int { return 2 }\n")
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", "feature")
	e.git(e.repo, "checkout", "-q", "dev/v1")

	// A fake clock per env (C-05); the local GitHub dates its runs by it.
	e.clk = clock.NewFake(time.Unix(1_800_000_000, 0))
	e.now = e.clk.Now
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e.actions != nil {
			e.actions(w, r)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/actions/runs") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":7,"name":"test","event":"push","status":"completed","conclusion":"success","run_number":1,"run_attempt":1,"created_at":%q,"run_started_at":%q,"updated_at":%q}]}`,
			e.now().UTC().Format(time.RFC3339), e.now().UTC().Format(time.RFC3339),
			e.now().UTC().Add(95*time.Second).Format(time.RFC3339))
	}))
	t.Cleanup(gh.Close)
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The keeper's part: once a deploy request is queued, the release of
		// the pushed commit becomes current and the service answers.
		ents, _ := os.ReadDir(filepath.Join(e.home, "keeper", "inbox"))
		e.deployReqs = len(ents)
		e.switchTo("foreman")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(health.Close)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !e.webLags {
			e.switchTo(webbuild.Name)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(web.Close)

	secrets := filepath.Join(clitest.ShortHome(t), "secrets")
	testkit.WriteFile(t, filepath.Join(secrets, "foreman.github.token"), strings.Repeat("t", 40))
	clitest.WriteConfig(t, e.home, map[string]string{
		"runtime.toml": "secrets_dir = \"" + secrets + "\"\n[parallel]\nworkers = 1\n[api]\nlisten = \"" + strings.TrimPrefix(health.URL, "http://") + "\"\n" +
			"[web]\nlisten = \"" + strings.TrimPrefix(web.URL, "http://") + "\"\n" +
			"[ship]\ngithub_api = \"" + gh.URL + "\"\nci_poll = \"1s\"\nci_timeout = \"1m\"\nverify_timeout = \"" + verify + "\"\n" + extraShip +
			"[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\nread_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n",
		"roles.toml":            clitest.LeakRolesTOML,
		"projects/foreman.toml": "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n",
		// The privacy gate refuses a home without the owner's word list (D-715).
		"sensitive-terms.txt":        globalWord + "\n",
		"projects/foreman.terms.txt": projectWord + "\n",
	})
	return e
}

func (e *shipEnv) ship(args ...string) (code int, out string) {
	var o, er bytes.Buffer
	code = shipcmd.RunHome(e.home, stepClock{e.clk}, shipcmd.RealGates, append([]string{"--dir", e.repo}, args...), &o, &er)
	return code, o.String() + er.String()
}

// test:ship-command-flow (D-267): `foreman ship` from the program entry point
// with real wiring (git, gates, forge client against a local GitHub, keeper
// inbox and health) merges the branch, pushes the CI branch and dev with the
// tested commit, queues the deploy and exits 0 only once the service reports
// that commit live and healthy.
func TestShipCommandFlow(t *testing.T) {
	e := newShipEnv(t)
	// With the home taken from the environment, as Run takes it; the other tests
	// name it and run in parallel.
	t.Setenv("FOREMAN_HOME", e.home)
	var o, er bytes.Buffer
	code := shipcmd.RunClock(stepClock{e.clk}, []string{"--dir", e.repo, "--skip", "deadcode", "--skip", "advisor", "task/feature"}, &o, &er)
	out := o.String() + er.String()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	dev := e.git(e.remote, "rev-parse", "dev/v1")
	if ci := e.git(e.remote, "rev-parse", "ci/dev"); ci != dev {
		t.Errorf("ci/dev %s != dev/v1 %s: the tested commit must be the pushed one", ci, dev)
	}
	if got := e.git(e.remote, "show", "dev/v1:a/b.go"); !strings.Contains(got, "func B()") {
		t.Errorf("the branch is not in dev/v1: %q", got)
	}
	if e.deployReqs != 1 {
		t.Errorf("deploy requests queued = %d, want 1", e.deployReqs)
	}
	ents, _ := os.ReadDir(filepath.Join(e.home, "keeper", "inbox"))
	var req struct {
		Service  string
		Services []string
	}
	if len(ents) == 1 {
		raw, _ := os.ReadFile(filepath.Join(e.home, "keeper", "inbox", ents[0].Name()))
		_ = json.Unmarshal(raw, &req)
	}
	if req.Service != "" || strings.Join(req.Services, ",") != "foreman,foreman-web" {
		t.Errorf("queued request = %+v, want one request for foreman and foreman-web (D-498)", req)
	}
	if !strings.Contains(out, "deployed and healthy: "+dev[:7]) {
		t.Errorf("output lacks the verified deploy:\n%s", out)
	}
	if recs, _ := filepath.Glob(filepath.Join(e.repo, ".local", "logs", "ship", "*.json")); len(recs) == 0 {
		t.Error("no run record written")
	}
}

// shipTwo gives the env a second task branch that touches another file.
func (e *shipEnv) shipTwo() {
	e.git(e.repo, "checkout", "-q", "-b", "task/other", "dev/v1")
	e.write(e.repo, "a/c.go", "package a\n\nfunc C() int { return 3 }\n")
	e.git(e.repo, "add", "-A")
	e.git(e.repo, "commit", "-q", "-m", "other")
	e.git(e.repo, "checkout", "-q", "dev/v1")
}

// test:ship-command-parity-flags (D-330): `foreman ship` takes repeatable
// --no-deadcode and --no-advisor naming a shipped branch; a branch that is not
// shipped is refused with exit 2 before anything is pushed; the CI run's time
// is printed as the "CI 用时" line.
func TestShipCommandParityFlags(t *testing.T) {
	t.Parallel()
	e := newShipEnv(t)
	e.shipTwo()
	before := e.git(e.remote, "rev-parse", "dev/v1")
	for _, flag := range []string{"--no-deadcode", "--no-advisor"} {
		code, out := e.ship(flag, "task/nope", "task/feature")
		if code != 2 || !strings.Contains(out, flag+` "task/nope" is not one of the branches being shipped`) {
			t.Errorf("%s unknown branch: exit %d:\n%s", flag, code, out)
		}
	}
	if after := e.git(e.remote, "rev-parse", "dev/v1"); after != before {
		t.Errorf("a refused ship moved dev/v1")
	}
	code, out := e.ship("--skip", "deadcode", "--no-deadcode", "task/feature", "--no-deadcode", "task/other",
		"--no-advisor", "task/feature", "--no-advisor", "task/other", "task/feature", "task/other")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"advisor skipped (task/feature, --no-advisor)", "advisor skipped (task/other, --no-advisor)", "CI 用时 1m35s"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// test:ship-command-cleanup-config (D-330): ship.cleanup_command from
// runtime.toml runs in the repository after a successful deploy and its
// "removed" lines reach the output; without the key nothing runs.
func TestShipCommandCleanupConfig(t *testing.T) {
	t.Parallel()
	script := filepath.Join(clitest.ShortHome(t), "sweep.sh")
	testkit.WriteFileMode(t, script, "#!/bin/sh\necho \"removed $(basename $(pwd)) ($1)\"\necho noise\n", 0o755)
	e := newShipEnvWith(t, "cleanup_command = \""+script+" --apply\"\n")
	code, out := e.ship("--skip", "deadcode", "--skip", "advisor", "task/feature")
	if code != 0 || !strings.Contains(out, "removed work (--apply)") || strings.Contains(out, "noise") {
		t.Errorf("configured sweep: exit %d:\n%s", code, out)
	}
	e2 := newShipEnv(t)
	code, out = e2.ship("--skip", "deadcode", "--skip", "advisor", "task/feature")
	if code != 0 || strings.Contains(out, "removed ") {
		t.Errorf("unconfigured: exit %d:\n%s", code, out)
	}
}

// test:ship-command-refusals (D-267): the command refuses a protected branch,
// a gate that may not be skipped, the removed --ack-rollback flag and a run
// inside the live service's process group, each with exit 2 and nothing pushed.
func TestShipCommandRefusals(t *testing.T) {
	t.Parallel()
	e := newShipEnv(t)
	before := e.git(e.remote, "rev-parse", "dev/v1")
	for name, args := range map[string][]string{
		"protected branch": {"main"},
		"dev branch":       {"dev/v1"},
		"unskippable gate": {"--skip", "fast", "task/feature"},
		"removed flag":     {"--ack-rollback", "task/feature"},
		"no branch":        {},
		"unknown flag":     {"--bogus", "task/feature"},
	} {
		if code, out := e.ship(args...); code != 2 {
			t.Errorf("%s: exit %d, want 2:\n%s", name, code, out)
		}
	}
	// A service living in this very process group: the deploy restart would
	// signal ship too.
	run := filepath.Join(e.home, "services", "foreman", "run")
	pid := `{"pid":` + strconv.Itoa(os.Getpid()) + `}`
	testkit.WriteFile(t, filepath.Join(run, "pid.json"), pid)
	if code, out := e.ship("task/feature"); code != 2 || !strings.Contains(out, "process group") {
		t.Errorf("same process group: exit %d:\n%s", code, out)
	}
	if after := e.git(e.remote, "rev-parse", "dev/v1"); after != before {
		t.Errorf("a refused ship moved dev/v1: %s -> %s", before, after)
	}
}

// test:ship-command-cosourced-output (D-498): the output of `foreman ship` names
// each verified service with its version and health.
func TestShipCommandCosourcedOutput(t *testing.T) {
	t.Parallel()
	e := newShipEnv(t)
	code, out := e.ship("--skip", "deadcode", "--skip", "advisor", "task/feature")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	dev := e.git(e.remote, "rev-parse", "dev/v1")
	for _, name := range []string{"foreman", "foreman-web"} {
		if want := name + " " + dev[:7] + " healthy"; !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// test:ship-command-cosourced-lag (D-498): when foreman switches to the pushed
// commit but foreman-web stays on the old release, `foreman ship` exits 30 and
// names foreman-web; foreman is not reported as the failure.
func TestShipCommandCosourcedLag(t *testing.T) {
	t.Parallel()
	e := newShipEnvFull(t, "", "1s", true)
	var o, er bytes.Buffer
	code := shipcmd.RunHome(e.home, stepClock{e.clk}, shipcmd.RealGates, []string{"--dir", e.repo, "--skip", "deadcode", "--skip", "advisor", "task/feature"}, &o, &er)
	out := o.String() + er.String()
	if code != 30 {
		t.Fatalf("exit %d, want 30:\n%s", code, out)
	}
	if !strings.Contains(out, "deploy not verified: foreman-web ") {
		t.Errorf("output does not name foreman-web:\n%s", out)
	}
	if strings.Contains(out, "deploy not verified: foreman ") {
		t.Errorf("foreman itself was reported as failing:\n%s", out)
	}
}

// stepClock is a fake clock whose waits end at once and move its time on by a
// thousandth of the wait: polling takes no wall time, yet a timeout is still
// reached after enough polls and the real local servers get time to answer.
type stepClock struct{ *clock.Fake }

func (c stepClock) After(d time.Duration) <-chan time.Time {
	c.Advance(d / 1000)
	ch := make(chan time.Time, 1)
	ch <- c.Now()
	return ch
}

// redCheck installs the repository's red-check script (.local/bin/redcheck.sh).
func (e *shipEnv) redCheck(script string) {
	testkit.WriteFileMode(e.t, filepath.Join(e.repo, ".local", "bin", "redcheck.sh"), script, 0o755)
}

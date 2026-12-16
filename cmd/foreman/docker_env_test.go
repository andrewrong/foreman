package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/testkit"
)

// dockerKeeper is a keeper built as `foreman keeper` builds it, over a keeper
// home that declares docker services, a local git remote as the fetch source and
// a fake docker CLI on PATH.
type dockerKeeper struct {
	home, sha, logFile string
	k                  *deploy.Keeper
	clk                *clock.Fake
	notices            *bytes.Buffer
}

func newDockerKeeper(t *testing.T, servicesTOML string) *dockerKeeper {
	t.Helper()
	home := keeperHome(t, servicesTOML)
	work := shortHome(t)
	remote := filepath.Join(work, "remote")
	bin := filepath.Join(work, "bin")
	for _, d := range []string{remote, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testkit.Git(t, remote, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(remote, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testkit.Git(t, remote, "add", "-A")
	testkit.Git(t, remote, "commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	dk := &dockerKeeper{home: home, sha: testkit.Git(t, remote, "rev-parse", "HEAD"), logFile: filepath.Join(work, "docker.log"),
		clk: clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)), notices: &bytes.Buffer{}}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", dk.logFile)
	t.Setenv("FAKE_DOCKER_STATE", filepath.Join(work, "state"))
	all, eff, err := loadKeeper(home)
	if err != nil {
		t.Fatal(err)
	}
	if dk.k, err = newKeeper(home, dk.clk, dk.notices, all, eff); err != nil {
		t.Fatal(err)
	}
	// Stands in for `foreman source fetch`: a local clone, no network.
	dk.k.Dep.Fetch = func(_ context.Context, _, dir string) error {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
				return err
			}
			testkit.Git(t, filepath.Dir(dir), "clone", "-q", "--no-checkout", remote, dir)
			return nil
		}
		testkit.Git(t, dir, "fetch", "-q", "--prune", "--tags", "origin")
		return nil
	}
	dk.k.Dep.Docker.(*dockerway.Way).Wait = func(_ context.Context, d time.Duration) error { dk.clk.Advance(d); return nil }
	return dk
}

// poll runs one keeper round.
func (dk *dockerKeeper) poll(t *testing.T) {
	t.Helper()
	if err := dk.k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// composeCalls are the fake docker's compose log lines.
func (dk *dockerKeeper) composeCalls() []string {
	raw, _ := os.ReadFile(dk.logFile)
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "compose") {
			out = append(out, l)
		}
	}
	return out
}

// deployed ships web once, so there is a release that runs.
func (dk *dockerKeeper) deployed(t *testing.T) {
	t.Helper()
	if err := RequestDeploy(dk.home, "web", "", false); err != nil {
		t.Fatal(err)
	}
	dk.poll(t)
}

// proposeAndApprove files `foreman config propose web env.GREETING <value>`,
// lets the keeper ask the owner, who approves, and returns the proposal's
// outcome.
func (dk *dockerKeeper) proposeAndApprove(t *testing.T, value string) string {
	t.Helper()
	t.Setenv("FOREMAN_HOME", dk.home)
	t.Setenv("FOREMAN_TEST_RUN", "1") // the keeper judges the candidate by running this binary as foreman (D-377)
	var out, errb bytes.Buffer
	if code := run([]string{"config", "propose", "web", "env.GREETING", value, "--reason", "r"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d %q", code, errb.String())
	}
	id := inboxRequests(t, dk.home)[0].ID
	dk.k.Owner = &approver{}
	dk.poll(t)
	dk.k.Owner.(*approver).approved = true
	dk.poll(t)
	_, outcome, _ := configedit.Outcome(dk.home, id)
	return outcome
}

// approver is the owner: it takes the config question and then answers apply.
type approver struct {
	deploy.Owner
	approved bool
}

func (a *approver) Ask(context.Context, ask.Ask) error { return nil }
func (a *approver) Answer(context.Context, string) (string, error) {
	if !a.approved {
		return "", nil
	}
	return "apply", nil
}

const dockerEnvServices = dockerService + "\n[services.web.env]\nGREETING = \"hello\"\nDSN_FILE = \"/srv/s/db.dsn\"\n"

// test:keeper-docker-env-edit-recreates (D-474): a `foreman config propose`
// env edit of a docker service, approved by the owner, reaches compose as the
// new process env of one `up -d --no-build` for that project, on the release
// that runs; the secrets path in the env is kept, services.toml holds the new
// value and the proposal ends applied.
func TestKeeperDockerEnvEditRecreates(t *testing.T) {
	dk := newDockerKeeper(t, dockerEnvServices)
	dk.deployed(t)
	before := len(dk.composeCalls())
	if outcome := dk.proposeAndApprove(t, "bonjour"); outcome != "applied" {
		t.Fatalf("outcome %q", outcome)
	}
	rel := filepath.Join(dk.home, "services", "web", "releases", dk.sha)
	want := "compose -p web --project-directory " + rel + " -f " + filepath.Join(rel, "compose.yaml") + " up -d --no-build KEEPER_SECRETS=/srv/s KEEPER_IMAGE=web:" + dk.sha[:7] + " GREETING=bonjour"
	if got := dk.composeCalls()[before:]; len(got) != 1 || got[0] != want {
		t.Fatalf("compose calls after the edit:\n%s\nwant %s", strings.Join(got, "\n"), want)
	}
	m, err := loadKeeperServices(dk.home)
	if err != nil || m["web"].Env["GREETING"] != "bonjour" || m["web"].Env["DSN_FILE"] != "/srv/s/db.dsn" {
		t.Fatalf("services after the edit: %v %v", m["web"].Env, err)
	}
}

// test:keeper-docker-env-edit-rolls-back (D-474): when compose refuses the new
// env, services.toml is restored, the project is brought up again with the old
// env, the proposal ends rolled back, and the compose output in the notice to
// the owner has the value masked.
func TestKeeperDockerEnvEditRollsBack(t *testing.T) {
	dk := newDockerKeeper(t, dockerEnvServices)
	dk.deployed(t)
	before := len(dk.composeCalls())
	if outcome := dk.proposeAndApprove(t, "boom"); outcome != "rolled-back" {
		t.Fatalf("outcome %q", outcome)
	}
	var greetings []string
	for _, l := range dk.composeCalls()[before:] {
		greetings = append(greetings, l[strings.LastIndex(l, "GREETING="):])
	}
	if strings.Join(greetings, ",") != "GREETING=boom,GREETING=hello" {
		t.Fatalf("compose calls: %v", greetings)
	}
	m, err := loadKeeperServices(dk.home)
	if err != nil || m["web"].Env["GREETING"] != "hello" {
		t.Fatalf("services after the rollback: %v %v", m["web"].Env, err)
	}
	if n := dk.notices.String(); !strings.Contains(n, "invalid GREETING=***") || strings.Contains(n, "GREETING=boom") {
		t.Fatalf("notices:\n%s", n)
	}
}

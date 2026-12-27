package loop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:prod-sessions-of-the-daemon-have-no-prod (D-648): the coder and reviewer
// sessions the running daemon starts get no prod socket in their environment and
// are marked as pipeline sessions.
func TestProdSessionsOfTheDaemonHaveNoProd(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	dumps := map[api.Role]string{}
	for _, role := range []api.Role{api.RoleCoder, api.RoleReviewer} {
		dumps[role] = filepath.Join(t.TempDir(), "env.txt")
		raw, err := os.ReadFile(s.F.Scripts[role])
		if err != nil {
			t.Fatal(err)
		}
		var sc scripted.Script
		if err := json.Unmarshal(raw, &sc); err != nil {
			t.Fatal(err)
		}
		dump := scripted.Action{Git: []string{"-c", "alias.dumpenv=!env >> " + dumps[role], "dumpenv"}}
		sc.Actions = append([]scripted.Action{dump}, sc.Actions...)
		if raw, err = json.Marshal(sc); err != nil {
			t.Fatal(err)
		}
		testkit.WriteFile(t, s.F.Scripts[role], string(raw))
	}
	sv := Serve(t, s.App, s.Cfg, s.Clk, app.DefaultTick, s.App.Sched.WaitSessions)
	<-sv.Ticks
	for i := 0; i < 200 && !s.AllDone(); i++ {
		sv.Step(app.DefaultTick)
	}
	sv.Stop()
	if !s.AllDone() {
		t.Fatalf("requirement not done; rows %v\n%s", s.Rows, sv.Out.String())
	}
	for role, path := range dumps {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s session did not run: %v", role, err)
		}
		if env := string(b); strings.Contains(env, "FOREMAN_PROD") || !strings.Contains(env, "FOREMAN_PIPELINE_SESSION=1\n") {
			t.Errorf("%s session environment:\n%s", role, env)
		}
	}
}

// test:prod-session-policy-denies-daemon-socket (D-648): with loopback binding
// on, the sandbox policy of a session lists nothing of the daemon's for unix
// sockets: db/foreman.sock, the only route to foreman prod, stays out of reach
// and denied for writes.
func TestProdSessionPolicyDeniesDaemonSocket(t *testing.T) {
	t.Parallel()
	home := testkit.ShortDir(t, "fmh")
	cfg := app.Config{Home: home, Project: "p", Path: "/usr/bin", LocalBind: true}
	in := app.SessionPolicy(cfg, filepath.Join(home, "projects", "p", "integrate"), filepath.Join(home, "projects", "p", "repo.git"), "main")
	in.SessionGit.Name, in.SessionGit.Email = "s", "s@users.noreply.example"
	in.RunTmp = filepath.Join(home, "runs", "r1", "tmp")
	in.SessionRepo = filepath.Join(home, "runs", "r1", "repo")
	for _, d := range append([]string{in.RunTmp, in.SessionRepo, in.ProjectCacheDir, filepath.Join(in.MirrorRepo, "objects")}, in.DenyWrite...) {
		testkit.Mkdir(t, d)
	}
	pol, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pol.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Network struct {
			AllowUnixSockets []string `json:"allowUnixSockets"`
		} `json:"network"`
		Filesystem struct {
			DenyWrite []string `json:"denyWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(realHome, "db")
	for _, p := range st.Network.AllowUnixSockets {
		if p == realHome || strings.HasPrefix(p, db) || strings.HasPrefix(db, p) {
			t.Errorf("allowUnixSockets lists %s, which reaches the daemon socket", p)
		}
	}
	if !slices.Contains(st.Filesystem.DenyWrite, db) {
		t.Errorf("denyWrite %v lacks the db directory with foreman.sock", st.Filesystem.DenyWrite)
	}
}

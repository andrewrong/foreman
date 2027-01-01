package main

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/ops/wincap"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/prompts"
)

const otherService = `
[services.jobs]
way = "host"
repo = "acme/other"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/jobs"]
`

// winRig is a home with a requirement window "foreman" opened through the real
// command, so that its sandbox profile and environment are the ones a window
// gets.
type winRig struct {
	t                     *testing.T
	home, user, proj, exe string
	profile               string
	env                   []string // what the window's session gets
	tmp                   string   // its TMPDIR
}

func newWinRig(t *testing.T) *winRig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := &winRig{t: t, home: clitest.ShortHome(t), user: filepath.Join(root, "user"), proj: filepath.Join(root, "proj"), exe: exe}
	if r.home, err = filepath.EvalSymlinks(r.home); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	write := func(path, body string) { testkit.WriteFileMode(t, path, body, 0o700) }
	write(filepath.Join(r.user, ".keep"), "")
	write(filepath.Join(r.proj, "README"), "p\n")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-qm", "base"}} {
		c := exec.Command("git", append([]string{"-C", r.proj, "-c", "user.name=t", "-c", "user.email=t@users.noreply.example"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write(filepath.Join(bin, "claude"), "#!/bin/sh\necho '[]'\n")
	write(filepath.Join(bin, "safehouse"), "#!/bin/sh\nfor a; do printf '%s\\000' \"$a\"; done > \"$0.argv\"\nenv > \"$0.env\"\n")
	write(filepath.Join(bin, "herdr"), "#!/bin/sh\necho '{\"result\":{}}'\n")
	write(filepath.Join(r.home, "windows", "config.toml"), "claude = \""+bin+"/claude\"\nsafehouse = [\""+bin+"/safehouse\"]\nherdr = \""+bin+"/herdr\"\n")
	project := func(repo string) string {
		return "repo_path = \"" + r.proj + "\"\ngithub_repo = \"" + repo + "\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n"
	}
	clitest.WriteConfig(t, r.home, map[string]string{
		"runtime.toml": "secrets_dir = \"" + root + "/secrets\"\ntmp_root = \"/tmp\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \"" + bin + "/srt\"\n" +
			"node_dir = \"" + bin + "\"\nread_paths = [\"" + bin + "\"]\ndeny_roots = [\"/var/empty\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n",
		"roles.toml":            leakRolesTOML,
		"projects/foreman.toml": project("acme/foreman"),
		"projects/other.toml":   project("acme/other"),
		"services.toml":         appService + otherService,
		"sensitive-terms.txt":   "zzz-private-term\n",
	})
	if err := os.MkdirAll(filepath.Join(r.home, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_HOME", r.home)
	t.Setenv("HOME", r.user)
	t.Setenv("FOREMAN_TEST_RUN", "1")
	for _, args := range [][]string{{"window", "add", "foreman", "--cwd", r.proj}, {"window", "_exec", "foreman"}} {
		if out, err := exec.Command(exe, args...).CombinedOutput(); err != nil {
			t.Fatalf("foreman %v: %v %s", args, err, out)
		}
	}
	env := testkit.ReadFile(t, filepath.Join(bin, "safehouse.env"))
	t.Cleanup(func() { removeWindowTmp(t, env) })
	for _, kv := range strings.Split(env, "\n") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			r.env = append(r.env, kv)
			if k == "TMPDIR" {
				r.tmp = v
			}
		}
	}
	for _, a := range strings.Split(testkit.ReadFile(t, filepath.Join(bin, "safehouse.argv")), "\x00") {
		if p, ok := strings.CutPrefix(a, "--append-profile="); ok {
			r.profile = testkit.ReadFile(t, p)
		}
	}
	if r.profile == "" || r.tmp == "" {
		t.Fatalf("no profile or TMPDIR: %q", env)
	}
	return r
}

// serve starts the daemon side on home's socket with the real window-cap wiring.
func serve(t *testing.T, home string) {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	db, err := sqlite.Open(context.Background(), filepath.Join(home, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	cfg := app.Config{Home: home, Clock: clk}
	src := server.Source{Work: db.Work, Clock: clk, Alive: func(int, string) bool { return false }, WindowCap: app.WindowCap(cfg, schema.RuntimeWindow{}, func(name string) (schema.Project, bool) {
		eff, err := schema.Load(home)
		if err != nil {
			return schema.Project{}, false
		}
		p, ok := eff.Projects[name]
		return p, ok
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: src.Handler()}
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close(); _ = db.Close() })
}

// run runs `foreman args` as the window's session does: a process of its own,
// with wrap in front of it.
func (r *winRig) run(wrap []string, stdin string, args ...string) (string, error) {
	r.t.Helper()
	argv := append(append(slices.Clone(wrap), r.exe), args...)
	c := exec.Command(argv[0], argv[1:]...)
	c.Dir = r.proj
	c.Env = append(slices.Clone(r.env), "FOREMAN_TEST_RUN=1", "FOREMAN_CPU_OFF=1")
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	return string(out), err
}

func (r *winRig) file(name, body string) string {
	r.t.Helper()
	p := filepath.Join(r.tmp, name)
	testkit.WriteFileMode(r.t, p, body, 0o600)
	return p
}

// sandbox is the command prefix that runs under the window's generated profile
// with the real macOS sandbox; nil where that cannot run (CI is Linux).
func (r *winRig) sandbox() []string {
	base := "(version 1)(allow default)(deny network-bind (local unix-socket))(deny network-outbound (remote unix-socket))\n"
	if exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").Run() != nil {
		return nil
	}
	return []string{"/usr/bin/sandbox-exec", "-p", base + r.profile}
}

// lockHome enforces the profile's file rules by permissions, where the sandbox
// cannot run: the project, and everything in home the profile gives the window
// no write access to, turn read-only.
func (r *winRig) lockHome() {
	r.t.Helper()
	var allowed []string
	for _, rule := range regexp.MustCompile(`(?m)^\(allow file-(?:read\* file-)?write\*(?:[^\n]|\n  )*`).FindAllString(r.profile, -1) {
		for _, m := range regexp.MustCompile(`\((?:subpath|literal) "([^"]*)"\)`).FindAllStringSubmatch(rule, -1) {
			if strings.HasPrefix(m[1], r.home+"/") {
				allowed = append(allowed, m[1])
			}
		}
	}
	if !slices.Contains(allowed, filepath.Join(r.home, "inbox")) {
		r.t.Fatalf("the profile's allowed writes were not read: %q", allowed)
	}
	old := map[string]fs.FileMode{}
	for _, root := range []string{r.home, r.proj} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if slices.Contains(allowed, p) {
				return fs.SkipDir
			}
			if d.IsDir() || d.Type().IsRegular() {
				info, err := d.Info()
				if err != nil {
					return err
				}
				old[p] = info.Mode().Perm()
			}
			return nil
		})
		if err != nil {
			r.t.Fatal(err)
		}
	}
	r.t.Cleanup(func() {
		for p, m := range old {
			_ = os.Chmod(p, m)
		}
	})
	for p, m := range old {
		if err := os.Chmod(p, m&^0o222); err != nil {
			r.t.Fatal(err)
		}
	}
}

// queued takes what is in keeper's inbox.
func queued(t *testing.T, home string) []deploy.Request {
	t.Helper()
	reqs := inboxRequests(t, home)
	if err := os.RemoveAll(filepath.Join(home, "keeper", "inbox")); err != nil {
		t.Fatal(err)
	}
	return reqs
}

const newBlock = "[services.extra]\nway = \"host\"\nrepo = \"acme/foreman\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/extra\"]\n"

var proposalID = regexp.MustCompile(`proposal (ce-[0-9a-f]+) queued`)

// test:window-config-propose-sandbox (D-727): `foreman config propose`,
// propose-service and proposal work from a requirement window under its
// generated sandbox profile: the daemon validates and writes the proposal,
// names the window as proposer, and takes nothing else.
func TestWindowConfigProposeSandbox(t *testing.T) {
	r := newWinRig(t)
	serve(t, r.home)
	wrap := r.sandbox()
	if wrap == nil {
		t.Log("sandbox-exec cannot run here: the profile is enforced by TestWindowConfigProposeProfile")
		t.Skip("no sandbox-exec")
	}
	// The window cannot write keeper's inbox itself.
	if out, err := exec.Command(wrap[0], wrap[1], wrap[2], "/bin/sh", "-c", "mkdir -p "+filepath.Join(r.home, "keeper", "inbox")+" && echo '{}' > "+filepath.Join(r.home, "keeper", "inbox", "x.json")).CombinedOutput(); err == nil {
		t.Fatalf("the sandbox let a window write keeper's inbox: %s", out)
	}
	proposals(t, r, r.home, wrap)
}

// test:window-config-propose-profile (D-727): the same where sandbox-exec
// cannot run (CI): everything the profile does not let the window write is
// read-only for the run.
func TestWindowConfigProposeProfile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	r := newWinRig(t)
	// The daemon is not sandboxed: it has a home of its own with the same
	// configuration and window registry, reached through the window's socket.
	daemon := clitest.ShortHome(t)
	for _, f := range []string{"config/runtime.toml", "config/roles.toml", "config/projects/foreman.toml", "config/projects/other.toml", "config/services.toml", "windows/foreman/window.toml"} {
		testkit.WriteFileMode(t, filepath.Join(daemon, f), testkit.ReadFile(t, filepath.Join(r.home, f)), 0o600)
	}
	serve(t, daemon)
	testkit.WriteFileMode(t, filepath.Join(r.home, "db", ".keep"), "", 0o600)
	if err := os.Symlink(server.SocketPath(daemon), server.SocketPath(r.home)); err != nil {
		t.Fatal(err)
	}
	r.lockHome()
	proposals(t, r, daemon, nil)
}

// proposals drives the three commands from the window and looks at what arrived
// in the daemon's keeper inbox.
func proposals(t *testing.T, r *winRig, daemonHome string, wrap []string) {
	t.Helper()
	one := func(args ...string) (deploy.Request, string) {
		t.Helper()
		out, err := r.run(wrap, "", args...)
		if err != nil {
			t.Fatalf("foreman %v: %v: %s", args, err, out)
		}
		reqs := queued(t, daemonHome)
		m := proposalID.FindStringSubmatch(out)
		if len(reqs) != 1 || reqs[0].Edit == nil || m == nil || m[1] != reqs[0].ID {
			t.Fatalf("foreman %v: printed %q, queued %+v", args, out, reqs)
		}
		return reqs[0], out
	}
	got, _ := one("config", "propose", "web", "env.GREETING", "hello", "--reason", "a new greeting", "--by", "owner-main")
	if e := *got.Edit; e.Service != "web" || e.Key != "env.GREETING" || e.Value != "hello" || e.Reason != "a new greeting" || e.Proposer != "window foreman" {
		t.Errorf("queued edit %+v", e)
	}
	got, _ = one("config", "propose-service", "extra", "--file", r.file("svc.toml", newBlock), "--reason", "a new worker")
	if e := *got.Edit; e.Service != "extra" || e.Block != newBlock || e.Reason != "a new worker" || e.Proposer != "window foreman" {
		t.Errorf("queued new service %+v", e)
	}
	if out, err := r.run(wrap, "", "config", "proposal", got.ID); err != nil || !strings.Contains(out, "pending") {
		t.Errorf("proposal before the keeper looked: %v %q", err, out)
	}

	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"secret key":      {[]string{"propose", "web", "env.API_TOKEN", "x", "--reason", "r"}, "密钥"},
		"argv key":        {[]string{"propose", "web", "run", "x", "--reason", "r"}, "可提议修改的范围"},
		"no reason":       {[]string{"propose", "web", "env.GREETING", "x"}, "理由"},
		"unknown service": {[]string{"propose", "nope", "env.GREETING", "x", "--reason", "r"}, "nope"},
		"another project": {[]string{"propose", "jobs", "env.GREETING", "x", "--reason", "r"}, "不属于项目 foreman"},
		"new service of another project": {[]string{"propose-service", "extra", "--reason", "r", "--file",
			r.file("other.toml", strings.Replace(newBlock, "acme/foreman", "acme/other", 1))}, "不属于项目 foreman"},
		"env move": {[]string{"env-split", "web", "--reason", "r"}, ""},
	} {
		out, err := r.run(wrap, "", append([]string{"config"}, c.args...)...)
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: %v %q", name, err, out)
		}
	}
	if reqs := queued(t, daemonHome); len(reqs) != 0 {
		t.Fatalf("a refused proposal was queued: %+v", reqs)
	}
}

// test:window-config-propose-only (D-727): the route takes a proposal of a
// requirement window and nothing else.
func TestWindowConfigProposeOnly(t *testing.T) {
	r := newWinRig(t)
	serve(t, r.home)
	testkit.WriteFileMode(t, filepath.Join(r.home, "windows", "main", "window.toml"), "id = \"main\"\nkind = \"dev\"\nproject = \"foreman\"\n", 0o600)
	send := func(window, input string) error {
		_, err := client.WindowCap(context.Background(), server.SocketPath(r.home), window, "config-propose", "", input)
		return err
	}
	good := `{"service":"web","key":"env.GREETING","value":"hi","reason":"r"}`
	for name, c := range map[string]struct{ window, input string }{
		"the main window":        {"main", good},
		"a pipeline session":     {"coder", good},
		"a restart":              {"foreman", `{"service":"web","restart":true}`},
		"a deploy":               {"foreman", `{"service":"web","key":"env.GREETING","value":"hi","reason":"r","manual":true}`},
		"an env move":            {"foreman", `{"service":"web","move":"split","reason":"r"}`},
		"a named proposer":       {"foreman", `{"service":"web","key":"env.GREETING","value":"hi","reason":"r","proposer":"owner"}`},
		"a block and a key":      {"foreman", `{"new_service":true,"service":"extra","key":"keep","value":"1","reason":"r","block":"[services.extra]\nrepo = \"acme/foreman\"\n"}`},
		"a block without flag":   {"foreman", `{"service":"extra","reason":"r","block":"[services.extra]\n"}`},
		"a second value":         {"foreman", good + good},
		"not a proposal at all":  {"foreman", "deploy web"},
		"an empty new service":   {"foreman", `{"new_service":true,"service":"extra","reason":"r"}`},
		"a deploy request's ids": {"foreman", `{"id":"x","sha":"abc","services":["web"]}`},
	} {
		if err := send(c.window, c.input); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if reqs := queued(t, r.home); len(reqs) != 0 {
		t.Fatalf("queued: %+v", reqs)
	}
	if err := send("foreman", good); err != nil {
		t.Fatal(err)
	}
	reqs := queued(t, r.home)
	if len(reqs) != 1 {
		t.Fatalf("queued: %+v", reqs)
	}
	want := deploy.Request{ID: reqs[0].ID, Edit: reqs[0].Edit}
	if a, b := mustJSON(t, reqs[0]), mustJSON(t, want); a != b {
		t.Errorf("more than an edit: %s", a)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test:window-config-propose-daemon-down (D-727): without the daemon a window
// gets a clear error and nothing is written; outside a window the command
// writes the inbox itself as before.
func TestWindowConfigProposeDaemonDown(t *testing.T) {
	r := newWinRig(t)
	args := []string{"config", "propose", "web", "env.GREETING", "hi", "--reason", "r"}
	out, err := r.run(nil, "", args...)
	if err == nil || !strings.Contains(out, "daemon is not running") || !strings.Contains(out, "nothing was proposed") {
		t.Errorf("daemon down: %v %q", err, out)
	}
	if reqs := queued(t, r.home); len(reqs) != 0 {
		t.Fatalf("queued without the daemon: %+v", reqs)
	}
	for _, role := range []string{"", "main", "coder"} {
		t.Setenv("FOREMAN_ROLE", role)
		var out, errb strings.Builder
		if code := run(append(slices.Clone(args), "--by", "me"), &out, &errb); code != 0 {
			t.Fatalf("role %q: exit %d %s", role, code, errb.String())
		}
		if reqs := queued(t, r.home); len(reqs) != 1 || reqs[0].Edit.Proposer != "me" {
			t.Errorf("role %q: queued %+v", role, reqs)
		}
	}
}

// probe is one command of an ability, run in the window.
type probe struct {
	args  []string
	stdin string
	want  string // in the output; "": the command must succeed
}

// test:window-abilities-write-paths (D-727): every listed ability is run as the
// window runs it, under the window's profile, so an ability whose write the
// sandbox refuses fails here. An ability without a probe fails too.
func TestWindowAbilitiesWritePaths(t *testing.T) {
	r := newWinRig(t)
	serve(t, r.home)
	wrap := r.sandbox()
	if wrap == nil {
		if os.Getuid() == 0 {
			t.Skip("permissions do not bind root")
		}
		// The daemon of this test writes nothing below, so locking the shared home
		// is enough here; config propose is TestWindowConfigProposeProfile's.
		r.lockHome()
	}
	draft := r.file("draft.json", exampleDraft(t))
	daemon := "daemon refused" // the socket was reached; the route is not wired here
	probes := map[string][]probe{
		"prod": {{args: []string{"prod", "foreman", "list"}, want: daemon},
			{args: []string{"prod", "foreman", "shot", "web", "/"}, want: daemon}},
		"database read": {{args: []string{"prod", "foreman", "sql", "main", "select 1"}, want: daemon}},
		"web":           nil, // claude's own tools
		// D-524 has the browser's sandbox test.
		"headless browser": nil,
		"draft": {{args: []string{"draft", "check", draft}}, {args: []string{"draft", "submit", draft}, want: "delivered to"},
			{args: []string{"draft", "fake", "--text", "-"}, stdin: "hello 12\n"}},
		"status": {{args: []string{"status"}}, {args: []string{"req", "R-1"}, want: "R-1"},
			{args: []string{"runs", "time", "R-1"}, want: "R-1"}, {args: []string{"runs", "waste"}}, {args: []string{"logs", "web", "--tail", "5"}, want: "web"}},
		"wait": {{args: []string{"req", "R-1"}, want: "R-1"}},
		"requirement actions": {{args: []string{"asks"}, want: daemon}, {args: []string{"answer", "Q-1", "a", "--reason", "r"}, want: daemon},
			{args: []string{"continue", "R-1"}, want: daemon}, {args: []string{"cancel", "R-1"}, want: daemon}},
		"config propose":  {{args: []string{"config", "proposal", "ce-0"}}},
		"window messages": {{args: []string{"window", "list"}, want: "to="}, {args: []string{"note", "hi"}, want: daemon}},
		"agy":             {{args: []string{"agy", "hi"}, want: "没有开启"}},
		"advisor":         nil, // switched off
		"diagnosing-bugs": nil, // a skill
		"plugin skills":   nil,
	}
	if wrap != nil {
		probes["config propose"] = append(probes["config propose"], probe{args: []string{"config", "propose", "web", "keep", "3", "--reason", "r"}})
	}
	for _, a := range wincap.Builtin(wincap.Facts{Kind: wincap.KindReq, Lean: true, Foreman: "foreman", Prod: prompts.DefaultProdCommands()}) {
		if _, ok := probes[a.Name]; !ok {
			t.Errorf("ability %q has no write-path probe", a.Name)
		}
	}
	refused := regexp.MustCompile(`(?i)operation not permitted|permission denied|readonly database|read-only file system`)
	check := func(p probe) {
		t.Helper()
		out, err := r.run(wrap, p.stdin, p.args...)
		switch {
		case refused.MatchString(out):
			t.Errorf("foreman %v is refused in the window: %s", p.args, out)
		case p.want == "" && err != nil:
			t.Errorf("foreman %v: %v: %s", p.args, err, out)
		case !strings.Contains(out, p.want):
			t.Errorf("foreman %v: want %q in %s", p.args, p.want, out)
		}
	}
	for _, list := range probes {
		for _, p := range list {
			check(p)
		}
	}
	// Not in the list of abilities, and by design refused: a window never writes a
	// mailbox (D-421), and env moves still write keeper's inbox directly.
	for _, args := range [][]string{{"window", "note", "foreman", "hi"}, {"config", "env-split", "web", "--reason", "r"}} {
		if out, err := r.run(wrap, "", args...); err == nil {
			t.Errorf("foreman %v now works in a window: give it a probe above: %s", args, out)
		}
	}
}

// exampleDraft is the foreman-submit skill's example for project foreman, with
// command items that run `true`.
func exampleDraft(t *testing.T) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(testkit.ReadFile(t, filepath.Join("..", "..", "skills", "foreman-submit", "example-draft.json"))), &m); err != nil {
		t.Fatal(err)
	}
	m["req_id"] = "R-foreman-1"
	m["after"] = []any{}
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		if o := o.(map[string]any); o["verify"] == "command" {
			o["verify_detail"] = "true"
		}
	}
	return mustJSON(t, m)
}

package window

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// rig drives Main with a fake process boundary: herdr and `claude agents` are
// answered from the fields below and the final exec is recorded, not run.
type rig struct {
	t               *testing.T
	home, user, cwd string
	exe             string
	environ         []string
	agents          string // `claude agents --json` output
	agentsErr       error
	tabs, panes     string
	herdrCalls      [][]string
	argv, env       []string
	dir, stdin      string
	out, errOut     bytes.Buffer
	notes           func() (string, error) // the daemon's open notes; nil: not wired
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, home: filepath.Join(root, "fh"), user: filepath.Join(root, "user"), cwd: filepath.Join(root, "proj"),
		exe: filepath.Join(root, "release", "foreman"), agents: "[]",
		tabs:    `{"result":{"tabs":[{"label":"main","tab_id":"w1:t1","workspace_id":"w1"}]}}`,
		panes:   `{"result":{"panes":[]}}`,
		environ: []string{"PATH=/bin", "HERDR_ENV=1", "HERDR_SOCKET_PATH=/x/herdr.sock"}}
	for _, d := range []string{r.home, r.user, r.cwd, filepath.Dir(r.exe)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.write(filepath.Join(r.home, "config", "runtime.toml"), runtimeTOML(filepath.Join(root, "secrets")))
	roles := ""
	for _, n := range schema.RoleNames() {
		roles += "[role." + n + "]\ntimeout = \"30m\"\n"
	}
	r.write(filepath.Join(r.home, "config", "roles.toml"), roles)
	return r
}

// runtimeTOML is a runtime.toml with only the owner-required keys.
func runtimeTOML(secrets string) string {
	return "secrets_dir = \"" + secrets + "\"\n[parallel]\nworkers = 2\n[sandbox]\nsrt_path = \"/srv/example/srt\"\n" +
		"node_dir = \"/srv/example/node\"\nread_paths = [\"/srv/example/go\"]\ndeny_roots = [\"/srv/example/ownerhome\"]\n" +
		"[session_git]\nname = \"foreman\"\nemail = \"foreman@users.noreply.example.com\"\n"
}

func (r *rig) write(path, content string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) read(path string) string {
	r.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *rig) win(id, name string) string { return filepath.Join(r.home, "windows", id, name) }

func (r *rig) run(args ...string) int {
	r.t.Helper()
	r.out.Reset()
	r.errOut.Reset()
	r.herdrCalls, r.argv, r.env, r.dir = nil, nil, nil, ""
	return Main(args, Env{
		Home: r.home, UserHome: r.user, Exe: r.exe, Cwd: r.cwd, Environ: r.environ,
		Socket:   func(home string) string { return filepath.Join(home, "db", "foreman.sock") },
		Notes:    r.notes,
		LookPath: func(name string) (string, error) { return "/opt/bin/" + filepath.Base(name), nil },
		Output: func(name string, args ...string) ([]byte, error) {
			switch filepath.Base(name) {
			case "claude":
				return []byte(r.agents), r.agentsErr
			case "herdr":
				r.herdrCalls = append(r.herdrCalls, args)
				switch args[0] + " " + args[1] {
				case "tab list":
					return []byte(r.tabs), nil
				case "pane list":
					return []byte(r.panes), nil
				case "tab create":
					return []byte(`{"result":{"tab":{"tab_id":"w1:t9"},"root_pane":{"pane_id":"w1:p9"}}}`), nil
				}
				return []byte(`{"result":{}}`), nil
			}
			return nil, errors.New("unexpected process " + name)
		},
		Exec: func(path string, argv, env []string, dir string) error {
			r.argv, r.env, r.dir = argv, env, dir
			// The window's temporary directory is made under the real /tmp.
			if tmp := r.envVar("TMPDIR"); strings.HasPrefix(tmp, filepath.Join(tmpDir(), "fw-")) {
				r.t.Cleanup(func() { _ = os.RemoveAll(tmp) })
			}
			return nil
		},
		Stdin: strings.NewReader(r.stdin), Stdout: &r.out, Stderr: &r.errOut,
	})
}

func (r *rig) ok(args ...string) {
	r.t.Helper()
	if code := r.run(args...); code != 0 {
		r.t.Fatalf("window %v: exit %d: %s", args, code, r.errOut.String())
	}
}

func (r *rig) herdr(prefix ...string) []string {
	for _, c := range r.herdrCalls {
		if len(c) >= len(prefix) && slices.Equal(c[:len(prefix)], prefix) {
			return c
		}
	}
	return nil
}

// envVar is the value of name in the environment the window was started with.
func (r *rig) envVar(name string) (value string) {
	for _, kv := range r.env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

// flag returns the value following name in argv.
func (r *rig) flag(name string) string {
	r.t.Helper()
	i := slices.Index(r.argv, name)
	if i < 0 || i+1 >= len(r.argv) {
		r.t.Fatalf("argv has no %s: %q", name, r.argv)
	}
	return r.argv[i+1]
}

func (r *rig) prefixed(prefix string) string {
	r.t.Helper()
	for _, a := range r.argv {
		if v, ok := strings.CutPrefix(a, prefix); ok {
			return v
		}
	}
	r.t.Fatalf("argv has no %s...: %q", prefix, r.argv)
	return ""
}

type settings struct {
	Inbound string            `json:"crossSessionInbound"`
	Env     map[string]string `json:"env"`
	Plugins map[string]bool   `json:"enabledPlugins"`
	Hooks   map[string][]struct {
		Hooks []struct{ Type, Command string }
	} `json:"hooks"`
}

func (r *rig) settings() settings {
	r.t.Helper()
	var s settings
	if err := json.Unmarshal([]byte(r.flag("--settings")), &s); err != nil {
		r.t.Fatal(err)
	}
	return s
}

// test:window-add-creates-data (D-372, D-373)
func TestWindowAddCreatesData(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	var toml = r.read(r.win("p0-req", "window.toml"))
	for _, want := range []string{`kind = "req"`, `profile = "lean"`, `project = "p0-req"`, `title = "p0-req"`, r.cwd} {
		if !strings.Contains(toml, want) {
			t.Errorf("window.toml lacks %q:\n%s", want, toml)
		}
	}
	r.read(r.win("p0-req", "role.md"))
	r.read(r.win("p0-req", "state.md"))
	r.ok("add", "main")
	if got := r.read(r.win("main", "window.toml")); !strings.Contains(got, `kind = "dev"`) {
		t.Errorf("main is not a dev window:\n%s", got)
	}
	for _, args := range [][]string{
		{"add", "p0-req"}, {"add", "../x"}, {"add", "Bad Id"}, {"add", "list"}, {"add", "add"},
		{"add", "p0-two", "--kind", "dev"}, {"add", "main2", "--cwd", "/"}, {"add", "p0-h", "--cwd", r.user},
	} {
		if r.run(args...) == 0 {
			t.Errorf("%v accepted", args)
		}
	}
}

// test:window-exec-requirement-argv (D-372, D-373)
func TestWindowExecRequirementArgv(t *testing.T) {
	r := newRig(t)
	secrets, dsn := filepath.Join(r.user, "secrets"), filepath.Join(r.user, "svc-secrets")
	extra := filepath.Join(r.user, "agy-home")
	for _, d := range []string{secrets, dsn, extra} {
		r.write(filepath.Join(d, "f"), "x")
	}
	r.write(filepath.Join(r.home, "config", "runtime.toml"), runtimeTOML(secrets))
	r.write(filepath.Join(r.home, "config", "projects", "demo.toml"),
		"repo_path = \"/work/demo\"\ngithub_repo = \"someone/demo\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n"+
			"[[database]]\nname = \"db\"\nkind = \"postgres\"\naccess = \"ro\"\ndsn_from = { dir = \""+dsn+"\", file = \"a.env\", key = \"K\" }\n")
	r.write(filepath.Join(r.home, "windows", "config.toml"),
		"claude = \"claude\"\nsafehouse = [\"safehouse\", \"--enable=clipboard\"]\nread_dirs = [\""+r.user+"\"]\ndeny_read = [\""+extra+"\"]\n")
	r.write(filepath.Join(r.user, ".claude", "settings.json"), `{"enabledPlugins":{"a@m":true,"b@m":false}}`)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "role.md"), "Only the billing module matters here.\n")
	r.ok("_exec", "p0-req")

	sep := slices.Index(r.argv, "--")
	if r.argv[0] != "/opt/bin/safehouse" || sep < 0 || r.argv[1] != "--enable=clipboard" {
		t.Fatalf("not run under safehouse: %q", r.argv)
	}
	if r.argv[sep+1] != "/opt/bin/claude" || !slices.Contains(r.argv, "--dangerously-skip-permissions") || r.flag("--name") != "p0-req" {
		t.Fatalf("claude argv: %q", r.argv[sep:])
	}
	for _, bad := range []string{"-c", "--continue", "--resume", "sh", "-lc"} {
		if slices.Contains(r.argv, bad) {
			t.Errorf("argv contains %s: %q", bad, r.argv)
		}
	}
	if !slices.Contains(r.argv, "--disable-slash-commands") {
		t.Error("lean profile keeps skills")
	}
	if !noModelPins(r) {
		t.Errorf("a requirement window pins model, effort or subagent model (D-376): %q", r.argv)
	}
	ro := strings.Split(r.prefixed("--add-dirs-ro="), ":")
	for _, want := range []string{r.home, r.user, filepath.Dir(r.exe)} {
		if !slices.Contains(ro, want) {
			t.Errorf("read dirs lack %s: %q", want, ro)
		}
	}
	profile := r.read(r.prefixed("--append-profile="))
	for _, want := range []string{
		`(deny file-write* (subpath "/"))`, `(subpath "` + r.cwd + `")`, `(subpath "` + secrets + `")`, `(subpath "` + dsn + `")`,
		`(subpath "` + extra + `")`, `(subpath "` + filepath.Join(r.user, ".ssh") + `")`,
		filepath.Join(r.home, "db", "foreman.sock"), `"` + ccSocks() + `"`, "/x/herdr.sock",
	} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile lacks %q:\n%s", want, profile)
		}
	}
	s := r.settings()
	if s.Inbound != "accept" || s.Env["FOREMAN_ROLE"] != "p0-req" || s.Env["FOREMAN_CALLER"] != "p0-req" || s.Env["FOREMAN_HOME"] != r.home {
		t.Errorf("settings: %+v", s)
	}
	if on, listed := s.Plugins["a@m"]; !listed || on {
		t.Errorf("lean profile keeps plugin a@m: %v", s.Plugins)
	}
	if !strings.Contains(r.prefixed("--env-pass="), "FOREMAN_ROLE") || !slices.Contains(r.env, "FOREMAN_ROLE=p0-req") {
		t.Errorf("FOREMAN_ROLE does not reach the session: %q", r.env)
	}
	for _, kv := range r.env {
		if strings.HasPrefix(kv, "HERDR_") {
			t.Errorf("a requirement window inherits %s: it could type into other panes", kv)
		}
	}
	if r.dir != r.cwd {
		t.Errorf("started in %s, want %s", r.dir, r.cwd)
	}
	prompt := r.flag("--append-system-prompt")
	for _, want := range []string{"Only the billing module matters here.", r.win("p0-req", "state.md"), "never owner approval", "[需回复]", "SendMessage", r.exe,
		// D-374: how a bug is chased without changing code or the live environment.
		"temporary copy", "foreman requirement", "Never answer an ask for the owner unless the owner told you to in this window", "Never change live data"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("role prompt lacks %q:\n%s", want, prompt)
		}
	}
}

// Build and package caches are the window's own: nothing it writes there is
// ever executed by a real build or another session.
// test:window-private-caches (D-374)
func TestWindowPrivateCaches(t *testing.T) {
	names := []string{"GOCACHE", "GOMODCACHE", "GOPATH", "GOBIN", "UV_CACHE_DIR", "PIP_CACHE_DIR", "npm_config_cache",
		"npm_config_store_dir", "YARN_CACHE_FOLDER", "CARGO_HOME", "XDG_CACHE_HOME", "MISE_CACHE_DIR"}
	r := newRig(t)
	r.environ = append(r.environ, "GOCACHE=/shared/go-build", "TMPDIR=/shared/tmp")
	r.ok("add", "p0-one")
	r.ok("add", "p0-two")
	seen := map[string]string{}
	for _, id := range []string{"p0-one", "p0-two"} {
		r.ok("_exec", id)
		own := filepath.Join(resolve(r.user), "Library", "Caches", "foreman-window", id+"-")
		passed := strings.Split(r.prefixed("--env-pass="), ",")
		settings := r.settings().Env
		profile := r.read(r.prefixed("--append-profile="))
		for _, name := range append([]string{"TMPDIR"}, names...) {
			v, want := r.envVar(name), own
			if name == "TMPDIR" {
				want = filepath.Join(tmpDir(), "fw-")
			}
			if !strings.HasPrefix(v, want) {
				t.Errorf("%s: %s = %q, want a directory under %s*", id, name, v, want)
			}
			if settings[name] != v || !slices.Contains(passed, name) {
				t.Errorf("%s: %s does not reach the session: settings %q, passed %v", id, name, settings[name], passed)
			}
			if other, ok := seen[v]; ok {
				t.Errorf("%s: %s shares %s with %s", id, name, v, other)
			}
			seen[v] = id + " " + name
		}
		cache := filepath.Dir(r.envVar("GOCACHE"))
		for _, dir := range []string{cache, r.envVar("TMPDIR")} {
			if st, err := os.Stat(dir); err != nil || !st.IsDir() {
				t.Errorf("%s: %s is not there, and the sandbox cannot create it: %v", id, dir, err)
			}
		}
		shared := filepath.Join(resolve(r.user), "Library", "Caches")
		if !strings.Contains(profile, `(subpath "`+cache+`")`) || strings.Contains(profile, `(subpath "`+shared+`")`) {
			t.Errorf("%s: profile does not narrow the caches to its own:\n%s", id, profile)
		}
	}
	r.ok("add", "main")
	r.ok("_exec", "main")
	if got := r.envVar("GOCACHE"); got != "/shared/go-build" || r.settings().Env["TMPDIR"] != "" {
		t.Errorf("the main window got private caches: GOCACHE=%q", got)
	}
}

// The development window is the one place that ships and deploys: no sandbox
// (D-373), so claude is started directly.
// test:window-exec-main-argv (D-372, D-373)
func TestWindowExecMainArgv(t *testing.T) {
	r := newRig(t)
	const session = "0a1b2c3d-0000-4000-8000-0123456789ab"
	r.ok("add", "main")
	r.write(r.win("main", "session"), session+"\n")
	r.ok("_exec", "main", "-c")
	if r.flag("--model") != "opus" || r.flag("--effort") != "medium" {
		t.Errorf("the main window must start on opus with medium effort, also on resume (D-376): %q", r.argv)
	}
	if r.argv[0] != "/opt/bin/claude" || r.flag("--name") != "foreman-main" || slices.Contains(r.argv, "--disable-slash-commands") {
		t.Fatalf("argv: %q", r.argv)
	}
	for _, bad := range []string{"--", "/opt/bin/safehouse"} {
		if slices.Contains(r.argv, bad) {
			t.Errorf("the main window runs under a sandbox (%s): %q", bad, r.argv)
		}
	}
	for _, a := range r.argv {
		if strings.HasPrefix(a, "--append-profile=") || strings.HasPrefix(a, "--env-pass=") || strings.HasPrefix(a, "--add-dirs-ro=") {
			t.Errorf("sandbox flag %s in %q", a, r.argv)
		}
	}
	if _, err := os.Stat(r.win("main", profileFile)); err == nil {
		t.Error("a sandbox profile was written for the main window")
	}
	if r.flag("--resume") != session || !slices.Contains(r.argv, "--dangerously-skip-permissions") ||
		!strings.Contains(r.flag("--append-system-prompt"), "development") {
		t.Errorf("claude flags: %q", r.argv)
	}
	if s := r.settings(); s.Env["FOREMAN_CALLER"] != "owner-main" || s.Env["CLAUDE_CODE_SUBAGENT_MODEL"] != "sonnet" || s.Plugins != nil {
		t.Errorf("settings: %+v", s)
	}
	for _, want := range []string{"HERDR_ENV=1", "FOREMAN_ROLE=main", "FOREMAN_CALLER=owner-main", "FOREMAN_HOME=" + r.home} {
		if !slices.Contains(r.env, want) {
			t.Errorf("the main window lacks %s: %q", want, r.env)
		}
	}
}

// A window must not open when the secret directories cannot be known.
// test:window-exec-refuses-broken-config (D-372, D-373)
func TestWindowExecRefusesBrokenConfig(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.write(filepath.Join(r.home, "config", "runtime.toml"), "secrets_dir = [")
	if r.run("_exec", "p0-req") == 0 || r.argv != nil {
		t.Fatalf("opened with a broken config: %q", r.argv)
	}
}

// test:window-refuses-hold (D-372, D-373)
func TestWindowRefusesHold(t *testing.T) {
	for _, file := range []string{"settings.json", "settings.local.json"} {
		r := newRig(t)
		r.ok("add", "p0-req")
		r.write(filepath.Join(r.cwd, ".claude", file), `{"crossSessionInbound":"hold"}`)
		for _, args := range [][]string{{"_exec", "p0-req"}, {"p0-req"}} {
			if r.run(args...) == 0 || r.argv != nil || r.herdr("pane", "run") != nil || !strings.Contains(r.errOut.String(), "hold") {
				t.Errorf("%s %v: opened despite hold: %s", file, args, r.errOut.String())
			}
		}
	}
}

// test:window-resume-by-recorded-id (D-372, D-373)
func TestWindowResumeByRecordedId(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	if r.run("_exec", "p0-req", "-c") == 0 || r.argv != nil {
		t.Fatal("resumed without a recorded session")
	}
	r.ok("_exec", "p0-req")
	hook := r.settings().Hooks["SessionStart"]
	if len(hook) != 1 || len(hook[0].Hooks) != 1 {
		t.Fatalf("hooks: %+v", hook)
	}
	cmd := hook[0].Hooks[0].Command
	want := "FOREMAN_HOME='" + r.home + "' '" + r.exe + "' window _record p0-req"
	if hook[0].Hooks[0].Type != "command" || cmd != want {
		t.Fatalf("hook command %q, want %q", cmd, want)
	}
	const id = "0f8b6a52-1111-4222-8333-944455556666"
	r.stdin = `{"session_id":"` + id + `","source":"startup"}`
	r.ok("_record", "p0-req")
	r.stdin = ""
	r.ok("_exec", "p0-req", "-c")
	if r.flag("--resume") != id || slices.Contains(r.argv, "--continue") {
		t.Fatalf("argv: %q", r.argv)
	}
	r.ok("_exec", "p0-req")
	if slices.Contains(r.argv, "--resume") {
		t.Fatal("a plain open resumed")
	}
	// A window can write its own session file, so its content is not trusted.
	r.write(r.win("p0-req", "session"), "--settings=/tmp/evil\n")
	if r.run("_exec", "p0-req", "-c") == 0 || r.argv != nil {
		t.Fatalf("argv from a forged session file: %q", r.argv)
	}
	r.stdin = `{"session_id":"x; rm"}`
	if r.run("_record", "p0-req") == 0 {
		t.Fatal("recorded a malformed id")
	}
}

// test:window-open-creates-tab (D-372, D-373)
func TestWindowOpenCreatesTab(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("p0-req")
	create := r.herdr("tab", "create")
	if !slices.Equal(create, []string{"tab", "create", "--workspace", "w1", "--cwd", r.cwd, "--label", "p0-req"}) {
		t.Fatalf("tab create: %q", create)
	}
	line := "FOREMAN_HOME='" + r.home + "' '" + r.exe + "' window _exec p0-req"
	if got := r.herdr("pane", "run"); !slices.Equal(got, []string{"pane", "run", "w1:p9", line}) {
		t.Fatalf("pane run: %q", got)
	}
	if r.herdr("pane", "rename", "w1:p9", "p0-req") == nil || r.herdr("tab", "focus", "w1:t9") == nil || r.argv != nil {
		t.Fatalf("herdr calls: %q", r.herdrCalls)
	}

	// An idle tab of this id is reused, one that runs an agent is left alone.
	r.tabs = `{"result":{"tabs":[{"label":"主会话","tab_id":"w1:t1","workspace_id":"w1"},{"label":"p0-req","tab_id":"w1:t2","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p2","tab_id":"w1:t2"}]}}`
	r.write(r.win("p0-req", "session"), "0f8b6a52-1111-4222-8333-944455556666\n")
	r.ok("p0-req", "-c")
	if r.herdr("tab", "create") != nil || r.herdr("pane", "run", "w1:p2", line+" -c") == nil {
		t.Fatalf("idle tab not reused: %q", r.herdrCalls)
	}
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p2","tab_id":"w1:t2","agent":"claude"}]}}`
	r.ok("p0-req")
	if r.herdr("tab", "create") == nil || r.herdr("pane", "run", "w1:p2") != nil {
		t.Fatalf("typed into a running agent: %q", r.herdrCalls)
	}
}

// test:window-open-switches-to-live (D-372, D-373)
func TestWindowOpenSwitchesToLive(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.agents = `[{"name":"p0-req","status":"idle","kind":"interactive"}]`
	r.tabs = `{"result":{"tabs":[{"label":"main","tab_id":"w1:t1","workspace_id":"w1"},{"label":"p0-req","tab_id":"w1:t2","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p2","tab_id":"w1:t2","agent":"claude"}]}}`
	r.ok("p0-req")
	if r.herdr("tab", "focus", "w1:t2") == nil || r.herdr("tab", "create") != nil || r.herdr("pane", "run") != nil {
		t.Fatalf("herdr calls: %q", r.herdrCalls)
	}
}

// test:window-refuses-duplicate (D-372, D-373)
func TestWindowRefusesDuplicate(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.agents = `[{"name":"p0-req","status":"busy"}]`
	for _, args := range [][]string{{"p0-req"}, {"_exec", "p0-req"}} {
		if r.run(args...) == 0 || r.argv != nil || r.herdr("pane", "run") != nil {
			t.Errorf("%v opened a duplicate", args)
		}
	}
	// Liveness unknown: nothing is opened either.
	r.agents, r.agentsErr = "", errors.New("boom")
	for _, args := range [][]string{{"p0-req"}, {"_exec", "p0-req"}} {
		if r.run(args...) == 0 || r.argv != nil || r.herdr("pane", "run") != nil {
			t.Errorf("%v opened without a liveness check", args)
		}
	}
}

// The window is "main", its claude session "foreman-main": SendMessage keeps
// "main" for the caller's own conversation.
// test:window-main-session-name (D-375)
func TestWindowMainSessionName(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.agents = `[{"name":"foreman-main","status":"idle"}]`
	r.ok("main")
	if r.herdr("tab", "focus", "w1:t1") == nil || r.herdr("pane", "run") != nil {
		t.Fatalf("the running main window was not switched to: %q", r.herdrCalls)
	}
	if r.run("_exec", "main") == 0 || r.argv != nil {
		t.Fatalf("a second main window started: %q", r.argv)
	}
	// A requirement window must not be able to take the name.
	if r.run("add", "foreman-main") == 0 {
		t.Fatal("added a window named like the main session")
	}
}

// test:window-list-status-from-claude-agents (D-372, D-373, D-375)
func TestWindowListStatusFromClaudeAgents(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	r.write(filepath.Join(r.home, "windows", "config.toml"), "claude = \"claude\"\n")
	list := func(agents string) []string {
		t.Helper()
		r.agents = agents
		r.ok("list")
		lines := strings.Split(strings.TrimSpace(r.out.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("list:\n%s", r.out.String())
		}
		return lines
	}
	row := func(line string, want ...string) {
		t.Helper()
		if got := strings.Fields(line); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
			t.Errorf("list row %q, want it to start with %q", line, want)
		}
	}
	lines := list(`[{"name":"foreman-main","status":"busy"},{"name":"other","status":"idle"}]`)
	row(lines[0], "main", "dev", "to=foreman-main", "运行中(busy)")
	row(lines[1], "p0-req", "req", "to=p0-req", "未运行")
	// The next call reads the sessions again: nothing is cached.
	lines = list(`[{"name":"p0-req"}]`)
	row(lines[0], "main", "dev", "to=foreman-main", "未运行")
	row(lines[1], "p0-req", "req", "to=p0-req", "运行中")
	if r.herdrCalls != nil {
		t.Errorf("list asked herdr: %q", r.herdrCalls)
	}
	// Unknown is not "not running"; the addresses are still shown.
	r.agentsErr = errors.New("boom")
	row(list("")[1], "p0-req", "req", "to=p0-req", "未知")
}

// An address comes from the id alone, so no id may get a reserved one or the
// address of another window.
// test:window-address-from-id (D-375)
func TestWindowAddressFromId(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"foreman-main", "team-lead"} {
		if r.run("add", id) == 0 {
			t.Errorf("added window %q", id)
		}
	}
	r.ok("add", "p0x-main")
	r.ok("_exec", "p0x-main")
	if r.flag("--name") != "p0x-main" {
		t.Errorf("argv: %q", r.argv)
	}
}

// noModelPins reports that the window pins neither a model, an effort nor a
// subagent model (D-376 leaves requirement windows on claude's defaults).
func noModelPins(r *rig) bool {
	return !slices.Contains(r.argv, "--model") && !slices.Contains(r.argv, "--effort") &&
		r.settings().Env["CLAUDE_CODE_SUBAGENT_MODEL"] == ""
}

package window

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/prompts"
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
	clk             *clock.Fake
	started         []started // detached processes the command launched (D-419)
	startErr        error
	reportErr       error       // makes `herdr pane report-agent-session` fail
	pane            fakePane    // what herdr holds for the window's pane (D-688)
	gone            atomic.Bool // the window's process has ended (D-517)
	promptErr       error       // makes `herdr agent prompt` fail
	prod            []prompts.ProdCommand
	modelEnv        map[string]string // Env.ModelEnv: runtime.toml [models] as the command resolves it (D-582)
	tmpRoot         string            // Env.TmpRoot: runtime.toml tmp_root as the command resolves it
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, home: filepath.Join(root, "fh"), user: filepath.Join(root, "user"), cwd: filepath.Join(root, "proj"),
		exe: filepath.Join(root, "release", "foreman"), agents: "[]", clk: clock.NewFake(time.Unix(1_800_000_000, 0)),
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
	// Requirement windows take their directory from the project config (D-482):
	// the projects the tests add windows for all live in the rig's cwd.
	for _, p := range []string{"p0-req", "p0-one", "p0-two", "p0x-main", "p1-req", "main-w", "alpha", "optdesk", "other"} {
		r.write(filepath.Join(r.home, "config", "projects", p+".toml"),
			"repo_path = \""+r.cwd+"\"\ngithub_repo = \"someone/"+p+"\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n")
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
	r.herdrCalls, r.argv, r.env, r.dir, r.started = nil, nil, nil, "", nil
	return Main(args, r.environment())
}

// environment is the Env of the rig's fake process boundary.
func (r *rig) environment() Env {
	return Env{
		Clock: r.clk,
		Pid:   windowPid,
		Alive: func(pid int) bool { return pid != windowPid || !r.gone.Load() },
		Start: func(path string, argv, env []string, dir string) error {
			r.started = append(r.started, started{path, argv, env, dir})
			return r.startErr
		},
		Home: r.home, UserHome: r.user, Exe: r.exe, Cwd: r.cwd, Environ: r.environ, ModelEnv: r.modelEnv,
		Socket:   func(home string) string { return filepath.Join(home, "db", "foreman.sock") },
		Notes:    r.notes,
		Prod:     r.prod,
		TmpRoot:  r.tmpRoot,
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
				case "agent prompt":
					return nil, r.promptErr
				case "pane report-agent-session":
					if r.reportErr != nil {
						return nil, r.reportErr
					}
					r.pane.report(args)
					return []byte(`{"result":{}}`), nil
				case "pane get":
					return r.pane.get()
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
			if tmp := r.envVar("TMPDIR"); strings.HasPrefix(tmp, filepath.Join(tmpDir(), "fw-")) || (r.tmpRoot != "" && strings.HasPrefix(tmp, filepath.Join(r.tmpRoot, "fw-"))) {
				r.t.Cleanup(func() { _ = os.RemoveAll(tmp) })
			}
			return nil
		},
		Stdin: strings.NewReader(r.stdin), Stdout: &r.out, Stderr: &r.errOut,
	}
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
	Inbound string                         `json:"crossSessionInbound"`
	Env     map[string]string              `json:"env"`
	Plugins map[string]bool                `json:"enabledPlugins"`
	Status  struct{ Type, Command string } `json:"statusLine"`
	Hooks   map[string][]struct {
		Hooks []struct{ Type, Command string }
	} `json:"hooks"`
}

// settingsKeys are the top-level keys of --settings, sorted.
func (r *rig) settingsKeys() []string {
	r.t.Helper()
	var s map[string]any
	if err := json.Unmarshal([]byte(r.flag("--settings")), &s); err != nil {
		r.t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(s))
}

func (r *rig) settings() settings {
	r.t.Helper()
	var s settings
	if err := json.Unmarshal([]byte(r.flag("--settings")), &s); err != nil {
		r.t.Fatal(err)
	}
	return s
}

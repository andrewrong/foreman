package main

import (
	"encoding/json"
	"github.com/andrewrong/foreman/internal/cli/devcmd"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/testkit"
)

// TestMain lets a test run this binary as foreman: the line `foreman window`
// types into a herdr tab, and the hook it gives claude, start a new process.
func TestMain(m *testing.M) {
	if os.Getenv("FOREMAN_TEST_RUN") == "1" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Setenv("FOREMAN_CPU_OFF", "1") // gates under test do not queue behind this machine's load
	os.Exit(m.Run())
}

// test:window-opens-from-cli (D-372, D-373): from `foreman window <id>` through
// the line typed into the tab to what safehouse is started with, and from the
// SessionStart hook to `-c`.
func TestWindowOpensFromCli(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, user, proj, bin := filepath.Join(root, "fh"), filepath.Join(root, "user"), filepath.Join(root, "proj"), filepath.Join(root, "bin")
	write := func(path, body string) { testkit.WriteFileMode(t, path, body, 0o700) }
	read := func(path string) string { return testkit.ReadFile(t, path) }
	write(filepath.Join(user, ".keep"), "")
	write(filepath.Join(proj, ".keep"), "")
	write(filepath.Join(bin, "claude"), "#!/bin/sh\nif [ \"$1\" = agents ]; then echo '[]'; exit 0; fi\nout=\"$0\"\nfor a; do printf '%s\\000' \"$a\"; done > \"$out.argv\"\n")
	write(filepath.Join(bin, "safehouse"), "#!/bin/sh\nout=\"$0\"\nfor a; do printf '%s\\000' \"$a\"; done > \"$out.argv\"\nenv > \"$out.env\"\npwd > \"$out.pwd\"\n")
	write(filepath.Join(bin, "herdr"), `#!/bin/sh
case "$1 $2" in
"tab list") echo '{"result":{"tabs":[{"label":"main","tab_id":"w1:t1","workspace_id":"w1"}]}}' ;;
"pane list") echo '{"result":{"panes":[]}}' ;;
"tab create") echo '{"result":{"tab":{"tab_id":"w1:t2"},"root_pane":{"pane_id":"w1:p2"}}}' ;;
"pane run") printf '%s' "$4" > "$0.line"; echo '{"result":{}}' ;;
*) echo '{"result":{}}' ;;
esac
`)
	write(filepath.Join(home, "windows", "config.toml"), "claude = \""+bin+"/claude\"\nsafehouse = [\""+bin+"/safehouse\"]\nherdr = \""+bin+"/herdr\"\n")
	write(filepath.Join(home, "config", "runtime.toml"), "secrets_dir = \""+root+"/secrets\"\ntmp_root = \"/tmp\"\n[models]\nopus = \"claude-opus-5-6\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \""+bin+"/srt\"\n"+
		"node_dir = \""+bin+"\"\nread_paths = [\""+bin+"\"]\ndeny_roots = [\"/var/empty\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n")
	write(filepath.Join(home, "config", "roles.toml"), leakRolesTOML)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("HOME", user)
	t.Setenv("FOREMAN_TEST_RUN", "1")

	cli := func(args ...string) {
		t.Helper()
		var out, errOut strings.Builder
		if code := run(append([]string{"window"}, args...), &out, &errOut); code != 0 {
			t.Fatalf("foreman window %v: exit %d: %s", args, code, errOut.String())
		}
	}
	sh := func(line, stdin string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", line)
		cmd.Stdin = strings.NewReader(stdin)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", line, err, out)
		}
	}
	started := func() []string {
		return strings.Split(strings.TrimSuffix(read(filepath.Join(bin, "safehouse.argv")), "\x00"), "\x00")
	}
	// The development window is not sandboxed (D-373): claude itself is started.
	startedDirect := func() []string {
		return strings.Split(strings.TrimSuffix(read(filepath.Join(bin, "claude.argv")), "\x00"), "\x00")
	}

	cli("add", "p0-req", "--cwd", proj)
	cli("p0-req")
	line := read(filepath.Join(bin, "herdr.line"))
	sh(line, "")

	argv := started()
	i := slices.Index(argv, "--settings")
	if i < 0 || !slices.Contains(argv, "p0-req") || !slices.Contains(argv, "--dangerously-skip-permissions") {
		t.Fatalf("safehouse argv: %q", argv)
	}
	if got := strings.TrimSpace(read(filepath.Join(bin, "safehouse.pwd"))); got != proj {
		t.Errorf("started in %s", got)
	}
	env := read(filepath.Join(bin, "safehouse.env"))
	if !strings.Contains(env, "FOREMAN_ROLE=p0-req\n") || !strings.Contains(env, "\nANTHROPIC_DEFAULT_OPUS_MODEL=claude-opus-5-6\n") || !strings.Contains(strings.Join(argv, " "), "ANTHROPIC_DEFAULT_OPUS_MODEL") {
		t.Errorf("FOREMAN_ROLE or the [models] mapping (D-582) is missing from the window env or --env-pass:\n%s\n%q", env, argv)
	}
	// D-374: the requirement window builds in caches of its own.
	if !strings.Contains(env, "GOCACHE="+filepath.Join(user, "Library", "Caches", "foreman-window", "p0-req-")) {
		t.Error("GOCACHE is not the window's own")
	}
	// D-514: runtime.toml tmp_root is where its temporary directory is made.
	// (the only root short enough to pass the config check on macOS is /tmp
	// itself, which resolves to its real path.)
	realTmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env, "\nFOREMAN_TMP_ROOT="+realTmp+"\n") {
		t.Errorf("tmp_root is not exported to the window:\n%s", env)
	}
	removeWindowTmp(t, env)
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(argv[i+1]), &settings); err != nil {
		t.Fatal(err)
	}

	const id = "0f8b6a52-1111-4222-8333-944455556666"
	sh(settings.Hooks["SessionStart"][0].Hooks[0].Command, `{"session_id":"`+id+`"}`)
	sh(line+" -c", "")
	argv = started()
	if j := slices.Index(argv, "--resume"); j < 0 || argv[j+1] != id {
		t.Fatalf("-c did not resume the recorded session: %q", argv)
	}

	// D-375: the address `window list` gives for the dev window is the session
	// name it starts with, fresh or resumed.
	name := func() string { return argv[slices.Index(argv, "--name")+1] }
	cli("add", "main", "--cwd", proj)
	cli("main")
	line = read(filepath.Join(bin, "herdr.line"))
	sh(line, "")
	if argv = startedDirect(); name() != "foreman-main" {
		t.Errorf("dev window session name: %q", name())
	}
	write(filepath.Join(home, "windows", "main", "session"), id+"\n")
	sh(line+" -c", "")
	if argv = startedDirect(); name() != "foreman-main" || !slices.Contains(argv, "--resume") || slices.ContainsFunc(argv, func(a string) bool { return strings.HasPrefix(a, "--append-profile=") }) {
		t.Fatalf("resumed dev window: name %q, argv %q", name(), argv)
	}
	checkProductionFollower(t)
	write(filepath.Join(user, ".claude", "sessions", "1.json"),
		`{"name":"foreman-main","messagingSocketPath":"`+listeningSocket(t)+`"}`)

	var out, errOut strings.Builder
	if code := run([]string{"window", "list"}, &out, &errOut); code != 0 {
		t.Fatalf("window list: exit %d: %s", code, errOut.String())
	}
	if got := out.String(); !strings.Contains(got, "to=foreman-main    运行中") || !strings.Contains(got, "to=p0-req          未运行") {
		t.Errorf("window list:\n%s", got)
	}
}

// listeningSocket is a session's message socket, under /tmp to keep its path
// short enough for a unix socket.
func listeningSocket(t *testing.T) string {
	t.Helper()
	dir := shortHome(t)
	l, err := net.Listen("unix", filepath.Join(dir, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().String()
}

// removeWindowTmp removes the requirement window's temporary directory the
// test made under the real /tmp.
func removeWindowTmp(t *testing.T, env string) {
	for _, kv := range strings.Split(env, "\n") {
		if dir, ok := strings.CutPrefix(kv, "TMPDIR="); ok && strings.Contains(dir, "/fw-") {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
		}
	}
}

// checkProductionFollower: production's own Env starts the session follower with
// this process's pid and can probe it (D-517).
func checkProductionFollower(t *testing.T) {
	t.Setenv("HERDR_PANE_ID", "w1:p9")
	pe, err := devcmd.WindowEnv(io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var follower []string
	pe.Start = func(_ string, argv, _ []string, _ string) error { follower = argv; return nil }
	pe.Exec = func(_ string, _, env []string, _ string) error {
		removeWindowTmp(t, strings.Join(env, "\n"))
		return nil
	}
	if code := window.Main([]string{"_exec", "p0-req"}, pe); code != 0 || pe.Alive == nil || !pe.Alive(os.Getpid()) {
		t.Fatalf("_exec with the production Env: exit %d, Alive set %v", code, pe.Alive != nil)
	}
	if n := len(follower); n == 0 || follower[n-1] != strconv.Itoa(os.Getpid()) || !slices.Contains(follower, "_report") {
		t.Errorf("follower argv %q does not end with this process's pid %d", follower, os.Getpid())
	}
	if code := window.Main([]string{"_report", "p0-req", "w1:p9", "-", strconv.Itoa(1 << 22)}, pe); code != 0 {
		t.Errorf("_report with the production Env: exit %d, want 0", code)
	}
}

package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	// shortSentinel is below the token minimum length, so reading it fails.
	shortSentinel = "LEAKSENTINEL-short-0123"
	// longSentinel passes the length rule; its file gets a mode that is refused.
	longSentinel = "LEAKSENTINEL.long.0123456789.abcdefghij.klmnop"
)

const leakRolesTOML = "[role.intake]\ntimeout = \"20m\"\n[role.planner]\ntimeout = \"20m\"\n[role.coder]\ntimeout = \"20m\"\n" +
	"[role.reviewer]\ntimeout = \"20m\"\n[role.rescuer]\ntimeout = \"20m\"\n[role.diagnoser]\ntimeout = \"20m\"\n[role.improver]\ntimeout = \"20m\"\n"

// leakScenario is one way a command is run with a secret injected. The secret
// is placed in the secrets directory (file content and mode) and in the model
// token environment variable.
type leakScenario struct {
	name     string
	args     []string
	secret   string
	fileMode os.FileMode
	runtime  string // extra runtime.toml text appended last
}

// leakTable lists every subcommand of cmd/foreman with the scenarios that
// inject a sentinel; TestLeakTableCoversCommands fails when commands() has a
// subcommand that is missing here (privguard P5).
func leakTable() map[string][]leakScenario {
	return map[string][]leakScenario{
		"version":   {{name: "secrets present", args: []string{"version"}, secret: shortSentinel, fileMode: 0o600}},
		"privguard": {{name: "not a repository", args: []string{"privguard", "scan", "/nonexistent"}, secret: shortSentinel, fileMode: 0o600}},
		"worktree":  {{name: "not a repository", args: []string{"worktree", "sweep", "--repo", "/nonexistent"}, secret: shortSentinel, fileMode: 0o600}},
		"status": {
			{name: "daemon not running", args: []string{"status"}, secret: shortSentinel, fileMode: 0o600},
		},
		"resume": {
			{name: "daemon not running", args: []string{"resume", "R-demo-1"}, secret: shortSentinel, fileMode: 0o600},
		},
		"continue": {
			{name: "daemon not running", args: []string{"continue", "R-demo-1"}, secret: shortSentinel, fileMode: 0o600},
		},
		"cancel": {
			{name: "daemon not running", args: []string{"cancel", "R-demo-1"}, secret: shortSentinel, fileMode: 0o600},
		},
		"answer": {
			{name: "daemon not running", args: []string{"answer", "Q-demo-1", "raise"}, secret: shortSentinel, fileMode: 0o600},
		},
		"note": {
			{name: "daemon not running", args: []string{"note", "list"}, secret: shortSentinel, fileMode: 0o600},
		},
		"agy": {{name: "daemon not running", args: []string{"agy", "question"}, secret: shortSentinel, fileMode: 0o600}},
		"asks": {
			{name: "daemon not running", args: []string{"asks"}, secret: shortSentinel, fileMode: 0o600},
		},
		"req": {
			{name: "daemon not running", args: []string{"req", "add", "demo", "a title"}, secret: shortSentinel, fileMode: 0o600},
		},
		"onboard": {
			{name: "daemon not running", args: []string{"onboard", "demo"}, secret: shortSentinel, fileMode: 0o600},
		},
		"keeper": {
			{name: "nothing to supervise", args: []string{"keeper"}, secret: shortSentinel, fileMode: 0o600},
		},
		"deploy": {
			{name: "unknown service", args: []string{"deploy", "svc"}, secret: shortSentinel, fileMode: 0o600},
		},
		"restart": {
			{name: "unknown service", args: []string{"restart", "svc"}, secret: shortSentinel, fileMode: 0o600},
		},
		"stop": {
			{name: "unknown service", args: []string{"stop", "svc"}, secret: shortSentinel, fileMode: 0o600},
		},
		"start": {
			{name: "unknown service", args: []string{"start", "svc"}, secret: shortSentinel, fileMode: 0o600},
		},
		"logs": {
			{name: "unknown service", args: []string{"logs", "svc"}, secret: shortSentinel, fileMode: 0o600},
		},
		"result": {
			{name: "no such file", args: []string{"result", "check", "/nonexistent/result.json"}, secret: shortSentinel, fileMode: 0o600},
		},
		"l0": {
			{name: "no plan", args: []string{"l0", "run", "/nonexistent/l0-plan.json"}, secret: shortSentinel, fileMode: 0o600},
		},
		"runs": {
			{name: "no database", args: []string{"runs", "waste"}, secret: shortSentinel, fileMode: 0o600},
		},
		"verify": {
			{name: "not a repository", args: []string{"verify", "--dir", "/nonexistent"}, secret: shortSentinel, fileMode: 0o600},
		},
		"draft": {
			{name: "missing file", args: []string{"draft", "check", "/nonexistent/draft.json"}, secret: shortSentinel, fileMode: 0o600},
		},
		"config": {
			{name: "no home", args: []string{"config", "check"}, secret: shortSentinel, fileMode: 0o600},
		},
		"source": {
			{name: "token too short", args: []string{"source", "fetch", "acme/widgets", "--dir", "/nonexistent/build/acme/widgets"}, secret: shortSentinel, fileMode: 0o600},
		},
		"prod": {
			{name: "daemon not running", args: []string{"prod", "--as", "ann", "demo", "list"}, secret: shortSentinel, fileMode: 0o600},
		},
		"hook": {
			{name: "unknown hook", args: []string{"hook", "nothing"}, secret: shortSentinel, fileMode: 0o600},
		},
		"window": {
			{name: "list", args: []string{"window", "list"}, secret: shortSentinel, fileMode: 0o600},
		},
		"ship": {
			{name: "not a repository", args: []string{"ship", "--dir", "/nonexistent", "task/x"}, secret: shortSentinel, fileMode: 0o600},
		},
		"web": {
			// A non-loopback listen makes foreman web exit at once; any valid web config would serve forever.
			{name: "web listen not loopback", args: []string{"web"}, secret: shortSentinel, fileMode: 0o600, runtime: "[web]\nlisten = \"0.0.0.0:27741\"\n"},
		},
		"resume-all": {
			{name: "daemon not running", args: []string{"resume-all"}, secret: shortSentinel, fileMode: 0o600},
		},
		"daemon": {
			{name: "token too short", args: []string{"daemon"}, secret: shortSentinel, fileMode: 0o600},
			{name: "token file readable by others", args: []string{"daemon"}, secret: longSentinel, fileMode: 0o644},
		},
	}
}

// leakEnv builds a FOREMAN_HOME with a valid-looking configuration, a secrets
// directory outside it, and a fake claude on PATH, then injects the secret.
func leakEnv(t *testing.T, sc leakScenario) (home string) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(root, "home")
	secretsDir := filepath.Join(root, "secrets")
	bin := filepath.Join(root, "bin")
	for _, d := range []string{home, secretsDir, bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, body string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "claude"), "#!/bin/sh\nexit 0\n", 0o700)
	write(filepath.Join(secretsDir, "foreman.github.token"), sc.secret+"\n", sc.fileMode)
	cfg := filepath.Join(home, "config")
	write(filepath.Join(cfg, "runtime.toml"), "secrets_dir = \""+secretsDir+"\"\n[parallel]\nworkers = 1\n[sandbox]\nsrt_path = \""+bin+"/srt\"\n"+
		"node_dir = \""+bin+"\"\nread_paths = [\""+bin+"\"]\ndeny_roots = [\"/var/empty\"]\n"+
		"[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"+sc.runtime, 0o600)
	write(filepath.Join(cfg, "roles.toml"), leakRolesTOML, 0o600)
	write(filepath.Join(cfg, "projects", "demo.toml"), "repo_path = \""+root+"\"\ngithub_repo = \"acme/widgets\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n", 0o600)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", sc.secret)
	return home
}

// filesContaining lists the files under dir whose content has the needle.
func filesContaining(t *testing.T, dir, needle string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(needle)) {
			hits = append(hits, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// TestLeakTableCoversCommands is test:leak-table-covers-commands (privguard
// P5): every subcommand has table entries, and running each with a sentinel
// secret never prints it to stdout or stderr or writes it under FOREMAN_HOME.
func TestLeakTableCoversCommands(t *testing.T) {
	table := leakTable()
	var missing, stale []string
	for name := range commands() {
		if len(table[name]) == 0 {
			missing = append(missing, name)
		}
	}
	for name := range table {
		if _, ok := commands()[name]; !ok {
			stale = append(stale, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("subcommands missing from the leak table: %s", strings.Join(missing, ", "))
	}
	if len(stale) > 0 {
		t.Errorf("leak table entries without a subcommand: %s", strings.Join(stale, ", "))
	}
	for name, scenarios := range table {
		for _, sc := range scenarios {
			t.Run(name+"/"+sc.name, func(t *testing.T) {
				home := leakEnv(t, sc)
				var out, errb bytes.Buffer
				code := run(sc.args, &out, &errb)
				t.Logf("exit %d, stderr: %s", code, errb.String())
				for stream, text := range map[string]string{"stdout": out.String(), "stderr": errb.String()} {
					if strings.Contains(text, sc.secret) {
						t.Errorf("%s of %v contains the sentinel:\n%s", stream, sc.args, text)
					}
				}
				for _, p := range filesContaining(t, home, sc.secret) {
					t.Errorf("sentinel written to %s", p)
				}
				if name == "daemon" && code == 0 {
					t.Errorf("daemon with an unreadable token must refuse to start; stdout %q", out.String())
				}
			})
		}
	}
}

func TestLeakTableDetectsMissingCommand(t *testing.T) {
	table := leakTable()
	delete(table, "status")
	missing := 0
	for name := range commands() {
		if len(table[name]) == 0 {
			missing++
		}
	}
	if missing != 1 {
		t.Errorf("a table without status must be missing exactly one command, got %d", missing)
	}
}

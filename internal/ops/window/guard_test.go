package window

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// hookOf returns the command and matcher of the PreToolUse hook in the
// window's --settings.
func (r *rig) hookOf() (matcher, command string) {
	r.t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	if err := json.Unmarshal([]byte(r.flag("--settings")), &s); err != nil {
		r.t.Fatal(err)
	}
	for _, g := range s.Hooks["PreToolUse"] {
		for _, h := range g.Hooks {
			return g.Matcher, h.Command
		}
	}
	return "", ""
}

// fire runs the window's real PreToolUse hook command (the settings line, with
// its arguments) on one tool call; it returns the exit code and the stderr
// message. subagent marks a call made by a subagent.
func (r *rig) fire(id string, call map[string]any, subagent bool) (int, string) {
	r.t.Helper()
	r.ok("_exec", id)
	_, line := r.hookOf()
	_, args, ok := strings.Cut(line, " window ")
	if !ok {
		r.t.Fatalf("the window has no guard hook: %q", line)
	}
	call["cwd"] = r.cwd
	if subagent {
		call["agent_id"] = "agent-1"
	}
	b, _ := json.Marshal(call)
	r.stdin = string(b)
	r.environ = append(r.environ, "TMPDIR="+filepath.Join(r.user, "tmp"))
	code := r.run(strings.Fields(args)...)
	return code, r.errOut.String()
}

func bash(cmd string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}}
}

func read(path string, limit int) map[string]any {
	in := map[string]any{"file_path": path}
	if limit > 0 {
		in["limit"] = limit
	}
	return map[string]any{"tool_name": "Read", "tool_input": in}
}

// A requirement window must not read project code and logs itself (D-583): the
// real hook command is in its settings and the foreman binary it names is the
// one that opened the window; a development window gets none.
// test:window-read-guard-wired (D-583)
func TestWindowReadGuardWired(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	matcher, line := r.hookOf()
	if matcher != "Bash|Monitor|Read|Grep|Glob" {
		t.Errorf("matcher %q", matcher)
	}
	if want := "FOREMAN_HOME='" + r.home + "' '" + r.exe + "' window _guard p0-req"; line != want {
		t.Errorf("hook command %q, want %q", line, want)
	}
	if !strings.Contains(r.flag("--append-system-prompt"), "Sonnet subagent") {
		t.Errorf("the role prompt does not tell the window to read large code through a subagent")
	}

	r.ok("add", "main")
	r.ok("_exec", "main")
	if m, line := r.hookOf(); line != "" {
		t.Errorf("the development window has a read guard: %q %q", m, line)
	}
}

// test:window-read-guard-blocks (D-583)
func TestWindowReadGuardBlocks(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	src := filepath.Join(r.cwd, "main.go")
	for name, call := range map[string]map[string]any{
		"read without limit":          read(src, 0),
		"read of 200 lines":           read(src, 200),
		"grep tool in the project":    {"tool_name": "Grep", "tool_input": map[string]any{"pattern": "x", "path": r.cwd}},
		"grep tool in the cwd":        {"tool_name": "Grep", "tool_input": map[string]any{"pattern": "x"}},
		"glob tool in the project":    {"tool_name": "Glob", "tool_input": map[string]any{"pattern": "*.go", "path": r.cwd}},
		"cat":                         bash("cat main.go"),
		"head":                        bash("head -n 100 " + src),
		"cat in a substitution":       bash("echo $(cat " + src + ")"),
		"cat after a pipe":            bash("ls | cat " + src),
		"recursive grep":              bash("grep -rn foo ."),
		"grep a project file":         bash("grep -n foo " + src),
		"sed over 15 lines":           bash("sed -n '1,200p' " + src),
		"sed substitution":            bash("sed 's/a/b/' " + src),
		"find in the project":         bash("find . -name '*.go'"),
		"git diff with a patch":       bash("git diff"),
		"git show a file":             bash("git show HEAD:main.go"),
		"git log -p":                  bash("git log -p -3"),
		"git grep":                    bash("git grep foo"),
		"cat after cd":                bash("cd " + r.cwd + " && cat main.go"),
		"two spot checks over budget": bash("sed -n '1,10p' " + src + " && sed -n '1,10p' " + src + " > /dev/null; sed -n '1,10p;20,29p' " + src),
		"unparsable":                  bash("cat ' " + src),
	} {
		code, msg := r.fire("p0-req", call, false)
		if code != 2 {
			t.Errorf("%s: exit %d, want 2 (stderr %q)", name, code, msg)
			continue
		}
		// The model is told what to do instead.
		for _, want := range []string{"Sonnet subagent", "sed -n", "<= 15"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: message lacks %q: %q", name, want, msg)
			}
		}
	}
}

// What a requirement window needs for its own work stays open.
// test:window-read-guard-allows (D-583)
func TestWindowReadGuardAllows(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	src := filepath.Join(r.cwd, "main.go")
	tmp := filepath.Join(r.user, "tmp")
	for name, call := range map[string]map[string]any{
		"own state file":       read(r.win("p0-req", "state.md"), 0),
		"state archive":        read(filepath.Join(r.win("p0-req", "state-archive"), "state-20261201.md"), 0),
		"role.md":              read(r.win("p0-req", "role.md"), 0),
		"draft in TMPDIR":      read(filepath.Join(tmp, "draft.yaml"), 0),
		"spot check by Read":   read(src, 15),
		"image":                read(filepath.Join(r.cwd, "shot.png"), 0),
		"grep tool in TMPDIR":  {"tool_name": "Grep", "tool_input": map[string]any{"pattern": "x", "path": tmp}},
		"sed of 15 lines":      bash("sed -n '1,15p' " + src),
		"sed of one line":      bash("sed -n '7p' " + src),
		"cat own state":        bash("cat " + r.win("p0-req", "state.md")),
		"cat draft by $TMPDIR": bash("cat $TMPDIR/draft.yaml"),
		"grep own draft":       bash("grep -n id " + filepath.Join(tmp, "draft.yaml")),
		"draft check":          bash("'" + r.exe + "' draft check $TMPDIR/draft.yaml"),
		"draft submit":         bash("foreman draft submit " + filepath.Join(tmp, "d.yaml")),
		"prod log":             bash("foreman prod log 2026-12-20 | head -50"),
		"prod sql":             bash(`foreman prod sql "select 1" | grep -c x`),
		"window list":          bash("foreman window list"),
		"note":                 bash("foreman note 'main must look at this'"),
		"ls":                   bash("ls " + r.cwd),
		"git status":           bash("git status --short"),
		"git log":              bash("git log --oneline -20"),
		"git diff stat":        bash("git diff --stat origin/main"),
		"git -C":               bash("git -C " + r.cwd + " log -1"),
		"project tests":        bash("go test ./internal/x/..."),
		"copy to TMPDIR":       bash("cp -r " + r.cwd + " $TMPDIR/copy"),
		"work in the copy":     bash("cd $TMPDIR/copy && grep -rn foo . && cat main.go"),
		"grep a pipe":          bash("git log --oneline | grep fix"),
		"heredoc draft":        bash("cat > $TMPDIR/d.yaml <<'EOF'\nid: x\nEOF"),
	} {
		if code, msg := r.fire("p0-req", call, false); code != 0 {
			t.Errorf("%s: exit %d, want 0: %s", name, code, msg)
		}
	}
}

// A subagent is where the reading is meant to happen.
// test:window-read-guard-subagent (D-583)
func TestWindowReadGuardSubagent(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	src := filepath.Join(r.cwd, "main.go")
	for name, call := range map[string]map[string]any{
		"read":      read(src, 0),
		"cat":       bash("cat " + src),
		"grep -r":   bash("grep -rn foo " + r.cwd),
		"grep tool": {"tool_name": "Grep", "tool_input": map[string]any{"pattern": "x", "path": r.cwd}},
	} {
		if code, msg := r.fire("p0-req", call, true); code != 0 {
			t.Errorf("subagent %s: exit %d: %s", name, code, msg)
		}
	}
}

// A broken hook must block, not let the call through (exit 1 would not).
// test:window-read-guard-fails-closed (D-583)
func TestWindowReadGuardFailsClosed(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	for name, in := range map[string]string{"not json": "{", "empty": ""} {
		r.stdin = in
		if code := r.run("_guard", "p0-req"); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
	r.stdin = `{"tool_name":"Bash","tool_input":{"command":"ls"}}`
	if code := r.run("_guard", "nowindow"); code != 2 {
		t.Errorf("unknown window: exit %d, want 2", code)
	}
}

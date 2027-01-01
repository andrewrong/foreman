package window

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hook runs `window <args>` as claude runs a hook and returns what the session
// receives as additional context; "" when nothing.
func (r *rig) hook(input string, args ...string) string {
	r.t.Helper()
	r.stdin = input
	r.ok(args...)
	if r.out.Len() == 0 {
		return ""
	}
	var out struct {
		HookSpecificOutput struct{ HookEventName, AdditionalContext string }
	}
	if err := json.Unmarshal(r.out.Bytes(), &out); err != nil {
		r.t.Fatalf("hook output is not JSON: %q", r.out.String())
	}
	return out.HookSpecificOutput.AdditionalContext
}

// prompt is the owner sending a message in window id.
func (r *rig) prompt(id string) string {
	r.t.Helper()
	return r.hook(`{"hook_event_name":"UserPromptSubmit"}`, "_drain", id)
}

// compact is claude compacting the session of window id.
func (r *rig) compact(id string) string {
	r.t.Helper()
	return r.hook(`{"hook_event_name":"SessionStart","source":"compact","session_id":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, "_record", id)
}

func (r *rig) ability(when, how string) {
	r.t.Helper()
	r.write(filepath.Join(r.home, "windows", "abilities.toml"),
		"[[ability]]\nname = \"tool\"\nwhen = \""+when+"\"\nhow = \""+how+"\"\nwindows = [\"req\"]\n")
}

// listRow is the `window list` row of window id while it runs.
func (r *rig) listRow(id string) string {
	r.t.Helper()
	r.agents = `[{"name":"` + sessionName(id) + `"}]`
	defer func() { r.agents = "[]" }()
	r.ok("list")
	for _, l := range strings.Split(r.out.String(), "\n") {
		if strings.HasPrefix(l, id+" ") {
			return l
		}
	}
	r.t.Fatalf("no row of %s:\n%s", id, r.out.String())
	return ""
}

// test:window-update-delivered-once (D-726)
func TestWindowUpdateDeliveredOnce(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ability("before", "usage one")
	r.ok("_exec", "p0-req")
	if got := r.prompt("p0-req"); got != "" {
		t.Fatalf("nothing changed, yet: %q", got)
	}

	r.ability("after", "usage two")
	r.write(r.win("p0-req", roleFile), "Ship on Fridays.\n")
	if got := r.hook(`{"hook_event_name":"PostToolUse"}`, "_drain", "p0-req"); got != "" {
		t.Errorf("delivered without a message of the owner: %q", got)
	}
	got := r.prompt("p0-req")
	for _, want := range []string{
		"foreman update of this window's own rules", "not written by the owner",
		"- tool: after", "## This project", "Ship on Fridays.", "usage two",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("update lacks %q:\n%s", want, got)
		}
	}
	// Only the changed sections.
	for _, not := range []string{"## State file", "## Messages between windows", "## web"} {
		if strings.Contains(got, not) {
			t.Errorf("update repeats the unchanged %q", not)
		}
	}
	if got := r.prompt("p0-req"); got != "" {
		t.Errorf("delivered twice: %q", got)
	}

	// A section that is gone is said to be gone, and a change back is a change.
	r.write(r.win("p0-req", roleFile), "")
	if got := r.prompt("p0-req"); !strings.Contains(got, "no longer applies") || !strings.Contains(got, "This project") {
		t.Errorf("removal not delivered: %q", got)
	}
}

// A compaction or /clear leaves the session with the text it started with, so
// what changed since is delivered again.
// test:window-update-after-compaction (D-726)
func TestWindowUpdateAfterCompaction(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	if got := r.compact("p0-req"); got != "" {
		t.Fatalf("nothing changed, yet: %q", got)
	}
	r.write(r.win("p0-req", roleFile), "Ship on Fridays.\n")
	r.prompt("p0-req")
	if got := r.compact("p0-req"); !strings.Contains(got, "Ship on Fridays.") {
		t.Errorf("not delivered again after compaction: %q", got)
	}
	if got := r.prompt("p0-req"); got != "" {
		t.Errorf("delivered twice: %q", got)
	}
}

// test:window-update-under-cap (D-726)
func TestWindowUpdateUnderCap(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	long := strings.Repeat("rule line\n", 1500) + "LAST RULE\n"
	r.write(r.win("p0-req", roleFile), long)
	r.ok("note", "p0-req", strings.Repeat("n", 3000))
	got := r.prompt("p0-req")
	update, _, _ := strings.Cut(got, "## Mailbox")
	if len(update) > 10_000-3000 {
		t.Errorf("update of %d bytes does not leave the mailbox room under the cap", len(update))
	}
	if !strings.Contains(got, "nnnn") || !strings.Contains(update, "This project") {
		t.Errorf("want the note and the changed section's title: %.600s", got)
	}
	path := ""
	for _, f := range strings.Fields(update) {
		if strings.HasSuffix(f, ".md") && filepath.IsAbs(f) {
			path = f
		}
	}
	if path == "" {
		t.Fatalf("no file named:\n%s", update)
	}
	if !strings.Contains(r.read(path), "LAST RULE") {
		t.Errorf("%s lacks the whole text", path)
	}
	// The sandbox of the window lets it write there, and so read it.
	cache, _ := privateDirs(r.environment(), "p0-req")
	if !within(path, cache) {
		t.Errorf("%s is not in the window's own cache %s", path, cache)
	}
}

// The hooks run the release that is current now, and a release alone asks for
// no reopening.
// test:window-hooks-follow-current-release (D-726)
func TestWindowHooksFollowCurrentRelease(t *testing.T) {
	r := newRig(t)
	service := filepath.Join(r.home, "services", "foreman")
	release := func(sha string) {
		r.write(filepath.Join(service, "releases", sha, "bin", "foreman"), "")
		_ = os.Remove(filepath.Join(service, "current"))
		if err := os.Symlink(filepath.Join("releases", sha), filepath.Join(service, "current")); err != nil {
			t.Fatal(err)
		}
		r.exe = filepath.Join(service, "releases", sha, "bin", "foreman")
	}
	release("aaa")
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	current := shellQuote(filepath.Join(service, "current", "bin", "foreman"))
	s := r.settings()
	for _, ev := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "PreToolUse"} {
		if c := s.Hooks[ev][0].Hooks[0].Command; !strings.Contains(c, current) {
			t.Errorf("%s runs a release, not the current one: %s", ev, c)
		}
	}
	release("bbb")
	if l := r.listRow("p0-req"); strings.Contains(l, staleMark) {
		t.Errorf("a release alone marks the window: %s", l)
	}
	if got := r.prompt("p0-req"); got != "" {
		t.Errorf("a release alone changes no text: %q", got)
	}
}

// Only what cannot arrive while the window runs is marked, and it is named.
// test:window-list-stale-instructions (D-706, D-726)
func TestWindowListStaleInstructions(t *testing.T) {
	r := newRig(t)
	r.notes = func() (string, error) { return "- n1: look at it\n", nil }
	r.ok("add", "main")
	r.ok("add", "p0-req")
	r.ok("_exec", "main")
	r.ok("_exec", "p0-req")
	unmarked := func(why string) {
		t.Helper()
		for _, id := range []string{"main", "p0-req"} {
			if l := r.listRow(id); strings.Contains(l, staleMark) {
				t.Errorf("%s: %s", why, l)
			}
		}
	}
	unmarked("just started")
	r.notes = nil
	r.write(r.win("p0-req", stateFile), "new state\n")
	r.write(r.win("p0-req", roleFile), "new rule\n")
	r.ability("w", "h")
	unmarked("text arrives live")

	marked := func(id string, names ...string) {
		t.Helper()
		l := r.listRow(id)
		_, mark, ok := strings.Cut(l, staleMark)
		if !ok {
			t.Fatalf("%s is not marked: %s", id, l)
		}
		for _, n := range []string{"沙箱", "启动参数", "设置", "钩子"} {
			if strings.Contains(mark, n) != slices.Contains(names, n) {
				t.Errorf("%s: %s named = %v: %s", id, n, !slices.Contains(names, n), l)
			}
		}
	}
	// Sandbox: another directory to read.
	toml := r.win("p0-req", windowFile)
	r.write(toml, r.read(toml)+"read_dirs = [\""+r.user+"\"]\n")
	marked("p0-req", "沙箱")
	r.ok("_exec", "p0-req")
	unmarked("reopened")

	// Settings: the model mapping.
	r.modelEnv = map[string]string{"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-5-6"}
	marked("p0-req", "设置")
	marked("main", "设置")
	r.ok("_exec", "p0-req")
	r.ok("_exec", "main")

	// Hook wiring and flags: another claude and another foreman.
	r.write(filepath.Join(r.home, "windows", "config.toml"), "claude = \"/opt/new/claude\"\nforeman = \"/opt/new/foreman\"\n")
	marked("main", "启动参数", "设置", "钩子")

	// Not running: nothing to reopen.
	r.ok("list")
	if strings.Contains(r.out.String(), staleMark) {
		t.Errorf("a window that is not running is marked:\n%s", r.out.String())
	}
	// A window without any record started without its skills.
	r.write(filepath.Join(r.home, "windows", "config.toml"), "")
	r.ok("_exec", "p0-req")
	if err := os.Remove(r.win("p0-req", "started.json")); err != nil {
		t.Fatal(err)
	}
	if l := r.listRow("p0-req"); !strings.Contains(l, staleMark) {
		t.Errorf("a window without a record is not marked: %s", l)
	}
}

// A window opened before this has no hook that brings text. Its mailbox hook is
// as old as the window and reaches it, so the daemon says it there, once, and
// no reopening is asked for.
// test:window-old-start-told-by-mailbox (D-726)
func TestWindowOldStartToldByMailbox(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("add", "main")
	r.ok("_exec", "p0-req")
	// What a start before D-726 left.
	if err := os.Remove(r.win("p0-req", "started.json")); err != nil {
		t.Fatal(err)
	}
	r.write(r.win("p0-req", "instructions.sha256"), "0000\n")
	tick := func() {
		t.Helper()
		if err := RefreshText(r.environment()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	if got := r.prompt("p0-req"); got != "" {
		t.Fatalf("a window that is not running was left a note: %q", got)
	}
	r.agents = `[{"name":"p0-req"}]`
	tick()
	got := r.prompt("p0-req")
	for _, want := range []string{"from foreman", "rules of this window changed", "not written by the owner"} {
		if !strings.Contains(got, want) {
			t.Errorf("note lacks %q:\n%s", want, got)
		}
	}
	path := r.win("p0-req", "current-text.md")
	if !strings.Contains(got, path) {
		t.Fatalf("note does not name %s:\n%s", path, got)
	}
	tick()
	if got := r.prompt("p0-req"); got != "" {
		t.Errorf("told twice: %q", got)
	}
	r.ability("w", "usage of today")
	tick()
	if got := r.prompt("p0-req"); !strings.Contains(got, path) || !strings.Contains(r.read(path), "usage of today") {
		t.Errorf("a later change: %q", got)
	}
	r.ok("list")
	if strings.Contains(r.out.String(), staleMark) {
		t.Errorf("a reopening is asked for:\n%s", r.out.String())
	}
}

// A running window of a start before D-717 was told the skills' old path, so
// the daemon keeps writing there; a new start loads the plugin alone and removes
// that layout, but follows no link.
// test:window-skill-path-stable (D-726)
func TestWindowSkillPathStable(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	path := r.win("p0-req", "abilities/skills/window-abilities/SKILL.md")
	generated := r.win("p0-req", "abilities/.claude")
	legacy := filepath.Join(generated, "skills", "window-abilities", "SKILL.md")
	r.write(legacy, "old\n")
	refresh := func(usage string) {
		t.Helper()
		r.ability("w", usage)
		if err := RefreshText(r.environment()); err != nil {
			t.Fatal(err)
		}
	}
	refresh("first usage")
	refresh("second usage")
	if !strings.Contains(r.read(legacy), "second usage") {
		t.Error("the --add-dir layout of a running window is not refreshed")
	}
	r.ok("_exec", "p0-req")
	if _, err := os.Lstat(generated); !os.IsNotExist(err) {
		t.Errorf("a new start keeps the --add-dir layout: %v", err)
	}
	refresh("third usage")
	if !strings.Contains(r.read(path), "third usage") {
		t.Errorf("%s is not refreshed", path)
	}
	if _, err := os.Lstat(generated); !os.IsNotExist(err) {
		t.Errorf("a refresh brings the old layout back: %v", err)
	}

	elsewhere := t.TempDir()
	r.write(filepath.Join(elsewhere, "skills", "mine"), "not foreman's\n")
	if err := os.Symlink(elsewhere, generated); err != nil {
		t.Fatal(err)
	}
	r.ok("_exec", "p0-req")
	if to, err := os.Readlink(generated); err != nil || to != elsewhere {
		t.Errorf("the link is gone: %q %v", to, err)
	}
	if got := r.read(filepath.Join(elsewhere, "skills", "mine")); got != "not foreman's\n" {
		t.Errorf("wrote through the link: %q", got)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "skills", "window-abilities")); err == nil {
		t.Error("a start wrote through the link")
	}
}

// test:window-continue-current-text (D-726)
func TestWindowContinueCurrentText(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"main", "p0-req"} {
		r.ok("add", id)
		r.ok("_exec", id)
		if slices.Contains(r.argv, "--system-prompt-snapshot") {
			t.Errorf("%s: a new conversation needs no flag: %q", id, r.argv)
		}
		r.compact(id) // records the session
		r.write(r.win(id, roleFile), "the rule of today\n")
		r.ok("_exec", id, "-c")
		if r.flag("--system-prompt-snapshot") != "off" || !strings.Contains(r.flag("--append-system-prompt"), "the rule of today") {
			t.Errorf("%s -c does not start with the current text: %q", id, r.argv)
		}
		if got := r.prompt(id); got != "" {
			t.Errorf("%s: delivered what the session started with: %q", id, got)
		}
	}
}

// A hook that fails keeps neither the message nor the mailbox back, and
// `window list` says so.
// test:window-update-failure-visible (D-726)
func TestWindowUpdateFailureVisible(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	// The session's role text can no longer be read.
	if err := os.Remove(r.win("p0-req", roleFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.win("p0-req", roleFile), 0o700); err != nil {
		t.Fatal(err)
	}
	r.ok("note", "p0-req", "a note")
	if got := r.prompt("p0-req"); !strings.Contains(got, "a note") || strings.Contains(got, "foreman update") {
		t.Errorf("want the note alone: %q", got)
	}
	if !strings.Contains(r.errOut.String(), roleFile) {
		t.Errorf("the log says nothing: %q", r.errOut.String())
	}
	if l := r.listRow("p0-req"); !strings.Contains(l, "实时更新失败") {
		t.Errorf("list says nothing: %s", l)
	}
	if err := os.Remove(r.win("p0-req", roleFile)); err != nil {
		t.Fatal(err)
	}
	r.prompt("p0-req")
	if l := r.listRow("p0-req"); strings.Contains(l, "实时更新失败") {
		t.Errorf("the failure stays after a success: %s", l)
	}
}

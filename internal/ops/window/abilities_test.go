package window

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const staleMark = "要重开"

// launch starts window id and returns what the session is given: the appended
// system prompt and the text of the generated skill.
func (r *rig) launch(id string) (prompt, skill string) {
	r.t.Helper()
	r.ok("_exec", id)
	prompt = r.flag("--append-system-prompt")
	skill = r.read(filepath.Join(r.flag("--add-dir"), ".claude", "skills", "window-abilities", "SKILL.md"))
	return prompt, skill
}

// line is the short-list line of the ability that starts with name.
func line(t *testing.T, prompt, name string) string {
	t.Helper()
	for _, l := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(l, "- "+name) {
			return l
		}
	}
	t.Fatalf("no line %q in the prompt:\n%s", name, prompt)
	return ""
}

func contains(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s does not say %q:\n%s", what, w, text)
		}
	}
}

// Every window is told its abilities, one line each; the usage is in the skill.
// test:window-ability-short-list (D-706)
func TestWindowAbilityShortList(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	for _, id := range []string{"main", "p0-req"} {
		prompt, skill := r.launch(id)
		for _, name := range []string{"prod (诊断器)", "web", "wait", "advisor", "config propose", "window messages"} {
			line(t, prompt, name)
		}
		contains(t, id+" wait line", line(t, prompt, "wait"), "live", "handed off", "dropped", "rejected", "only the owner can decide goes to the owner")
		contains(t, id+" web line", line(t, prompt, "web"), "WebFetch", "WebSearch", "foreman prod")
		contains(t, id+" advisor line", line(t, prompt, "advisor"), "NOT AVAILABLE", "main")
		if strings.Contains(prompt, "log <service>") || strings.Contains(prompt, "{abilities}") {
			t.Errorf("%s: the usage belongs in the skill:\n%s", id, prompt)
		}
		contains(t, id+" prompt", prompt, "window-abilities", "Never read credentials", "Never use gh", "live version")
		contains(t, id+" skill", skill, "name: window-abilities\n", "description: ", "## prod (诊断器)", "log <service>", "foreman' req <requirement-id>")
	}
	prompt, _ := r.launch("p0-req")
	line(t, prompt, "draft (投需求)")
	for _, p := range []string{filepath.Join(r.cwd, ".claude", "skills", "window-abilities"), filepath.Join(r.user, ".claude")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("the generated skill was written into %s", p)
		}
	}
}

// A lean requirement window gets the pipeline's diagnosing skill, from the one
// text foreman carries, and no other plugin skill; windows with the plugin on
// get no second copy.
// test:window-diagnosing-skill (D-710)
func TestWindowDiagnosingSkill(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	prompt, abilities := r.launch("p0-req")

	l := line(t, prompt, "diagnosing-bugs")
	contains(t, "registry line", l, "cause is not obvious", "before writing the requirement",
		"copy under $TMPDIR", "foreman prod", "never edit the project", "into the requirement")
	if strings.Contains(l, "NOT AVAILABLE") {
		t.Errorf("still unavailable: %s", l)
	}
	contains(t, "other plugin skills", line(t, prompt, "plugin skills (tdd"), "NOT AVAILABLE", "plugins off")
	contains(t, "abilities skill", abilities, "## diagnosing-bugs", "/diagnosing-bugs")

	root := filepath.Join(r.flag("--add-dir"), ".claude", "skills")
	file := filepath.Join(root, "diagnosing-bugs", "SKILL.md")
	skill := r.read(file)
	if !strings.HasPrefix(skill, "---\nname: diagnosing-bugs\ndescription: ") {
		t.Errorf("frontmatter:\n%s", skill)
	}
	contains(t, "the one source", skill, r.read(filepath.Join("..", "..", "..", "prompts", "skills", "diagnosing-bugs.md")))
	contains(t, "adapter", skill, "these rules win", "Never edit the project", "never commit", "$TMPDIR", "foreman' prod", "ask the owner", "into the requirement")
	// What `window list` compares covers the new skill too.
	mark := strings.ReplaceAll(prompt+abilities+skill, shellQuote(r.exe), "foreman")
	if got := strings.TrimSpace(r.read(r.win("p0-req", "instructions.sha256"))); got != fmt.Sprintf("%x", sha256.Sum256([]byte(mark))) {
		t.Errorf("the recorded digest does not cover the diagnosing skill")
	}
	if !strings.Contains(r.flag("--settings"), "enabledPlugins") {
		t.Error("the window is no longer lean")
	}

	mainPrompt, _ := r.launch("main")
	if strings.Contains(mainPrompt, "diagnosing-bugs") {
		t.Errorf("main has the plugin:\n%s", mainPrompt)
	}
	noSkill := func(what string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(r.flag("--add-dir"), ".claude", "skills", "diagnosing-bugs")); err == nil {
			t.Errorf("%s was given a second copy", what)
		}
	}
	noSkill("main")
	// A window that turns its plugins on again loses the copy of an earlier start.
	toml := r.win("p0-req", "window.toml")
	r.write(toml, strings.Replace(r.read(toml), "lean", "full", 1))
	r.launch("p0-req")
	noSkill("a full requirement window")
}

// A script of this machine registered in abilities.toml reaches the windows it
// names, with its real path.
// test:window-local-abilities (D-706)
func TestWindowLocalAbilities(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	tool := r.tool("ask-advisor.sh")
	r.write(filepath.Join(r.home, "windows", "abilities.toml"), `
[[ability]]
name = "ask-advisor"
when = "a second opinion on a hard choice"
how = "run {tool} <brief.md> [model, default fable] [full]"
replaces = "advisor"
script = "ask-advisor.sh"

[[ability]]
name = "main-only"
when = "for main"
how = "nothing"
windows = ["main"]
`)
	for _, id := range []string{"main", "p0-req"} {
		prompt, skill := r.launch(id)
		contains(t, id+" line", line(t, prompt, "ask-advisor"), "a second opinion on a hard choice")
		contains(t, id+" skill", skill, "## ask-advisor", "run "+shellQuote(tool)+" <brief.md>", "Replaces: advisor")
		if strings.Contains(prompt, "- advisor") {
			t.Errorf("%s: a replacement is registered, yet advisor is listed as gone:\n%s", id, prompt)
		}
		if has := strings.Contains(prompt, "- main-only"); has != (id == "main") {
			t.Errorf("%s: main-only listed = %v", id, has)
		}
	}
}

func (r *rig) tool(name string) string {
	r.t.Helper()
	path := filepath.Join(r.home, "windows", "tools", name)
	r.write(path, "#!/bin/sh\n")
	if err := os.Chmod(path, 0o700); err != nil {
		r.t.Fatal(err)
	}
	return path
}

// Whatever is wrong with the registry or the tools directory, the window opens
// and both it and `window list` say what is wrong.
// test:window-abilities-file-problems (D-706)
func TestWindowAbilitiesFileProblems(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	file := filepath.Join(r.home, "windows", "abilities.toml")
	for _, tc := range []struct {
		name, toml, script string
		wants, listed      []string
	}{
		{name: "broken", toml: "[[ability\n", wants: []string{"abilities.toml"}},
		{name: "unknown key", toml: "[[ability]]\nname = \"newer\"\nwhen = \"w\"\nhow = \"h\"\nfuture_key = 1\n",
			wants: []string{"future_key"}, listed: []string{"newer"}},
		{name: "no name", toml: "[[ability]]\nwhen = \"w\"\n", wants: []string{"name"}},
		{name: "unregistered script", script: "stray.sh", wants: []string{"stray.sh"}},
		{name: "missing script", toml: "[[ability]]\nname = \"gone\"\nwhen = \"w\"\nhow = \"{tool}\"\nscript = \"gone.sh\"\n",
			wants: []string{"gone.sh"}, listed: []string{"gone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.t = t
			if err := os.RemoveAll(filepath.Join(r.home, "windows", "tools")); err != nil {
				t.Fatal(err)
			}
			r.write(file, tc.toml)
			if tc.script != "" {
				r.tool(tc.script)
			}
			prompt, _ := r.launch("p0-req")
			contains(t, "prompt", prompt, tc.wants...)
			line(t, prompt, "prod")
			for _, name := range tc.listed {
				line(t, prompt, name)
			}
			if tc.name == "missing script" {
				contains(t, "line", line(t, prompt, "gone"), "NOT AVAILABLE")
			}
			r.ok("list")
			contains(t, "window list", r.out.String(), tc.wants...)
		})
	}
}

// What can be missing is probed at open, from files only, and said.
// test:window-ability-probes (D-706)
func TestWindowAbilityProbes(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	probed := []string{"database read", "headless browser", "agy"}
	prompt, _ := r.launch("p0-req")
	for _, name := range probed {
		contains(t, name, line(t, prompt, name), "NOT AVAILABLE", "main")
	}
	r.ok("list")
	contains(t, "window list", r.out.String(), "缺：database read (只读查库)、headless browser、agy (Gemini)")

	shell := r.tool("chrome-headless-shell")
	runtime := filepath.Join(r.home, "config", "runtime.toml")
	r.write(runtime, strings.Replace(r.read(runtime), "[sandbox]\n", "[sandbox]\nheadless_shell = \""+shell+"\"\n", 1))
	project := filepath.Join(r.home, "config", "projects", "p0-req.toml")
	r.write(project, r.read(project)+"[window]\nagy_enabled = true\n[[database]]\nname = \"app\"\nkind = \"sqlite\"\npath = \"/srv/example/app.db\"\naccess = \"ro\"\n")
	prompt, skill := r.launch("p0-req")
	for _, name := range probed {
		if l := line(t, prompt, name); strings.Contains(l, "NOT AVAILABLE") {
			t.Errorf("configured, yet: %s", l)
		}
	}
	contains(t, "skill", skill, shell)
	r.ok("list")
	if strings.Contains(r.out.String(), "缺：") {
		t.Errorf("nothing is missing, yet:\n%s", r.out.String())
	}
}

// A window that may ask Gemini is told when to, that the question leaves the
// machine, what never goes in it and what a refusal means.
// test:window-agy-ability-text (D-711)
func TestWindowAgyAbilityText(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	project := filepath.Join(r.home, "config", "projects", "p0-req.toml")
	r.write(project, r.read(project)+"[window]\nagy_enabled = true\n")
	prompt, skill := r.launch("p0-req")
	contains(t, "agy line", line(t, prompt, "agy"), "second opinion", "another model family")
	contains(t, "skill", skill, "agy - < <file>", "outside service", "holdings, amounts, accounts, children's data, names or secrets", "nothing was sent", "do not reword")
}

// The whole start is spelled out: a flag, setting or variable that appears or
// disappears must be a decision, not something a directory brings.
// test:window-launch-snapshot (D-706)
func TestWindowLaunchSnapshot(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	for _, tc := range []struct {
		id              string
		flags, settings []string
		env             []string
	}{
		{"main", []string{"--dangerously-skip-permissions", "--name", "--settings", "--append-system-prompt", "--add-dir", "--autocompact", "--model", "--effort"},
			[]string{"crossSessionInbound", "env", "hooks", "statusLine"},
			[]string{"CLAUDE_CODE_DISABLE_ADVISOR_TOOL", "CLAUDE_CODE_SUBAGENT_MODEL", "FOREMAN_CALLER", "FOREMAN_HOME", "FOREMAN_ROLE"}},
		{"p0-req", []string{"--dangerously-skip-permissions", "--name", "--settings", "--append-system-prompt", "--add-dir", "--autocompact"},
			[]string{"crossSessionInbound", "enabledPlugins", "env", "hooks", "statusLine"},
			[]string{"CARGO_HOME", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL", "FOREMAN_CALLER", "FOREMAN_HOME", "FOREMAN_ROLE",
				"GOBIN", "GOCACHE", "GOMODCACHE", "GOPATH", "MISE_CACHE_DIR", "PIP_CACHE_DIR", "TMPDIR", "UV_CACHE_DIR", "XDG_CACHE_HOME",
				"YARN_CACHE_FOLDER", "npm_config_cache", "npm_config_store_dir", "pnpm_config_cache_dir", "pnpm_config_store_dir"}},
	} {
		r.ok("_exec", tc.id)
		argv := r.argv
		if i := slices.Index(argv, "--"); i >= 0 {
			argv = argv[i+2:]
		} else {
			argv = argv[1:]
		}
		var flags []string
		for _, a := range argv {
			if strings.HasPrefix(a, "--") {
				flags = append(flags, a)
			}
		}
		if !slices.Equal(flags, tc.flags) {
			t.Errorf("%s flags = %q, want %q", tc.id, flags, tc.flags)
		}
		s := r.settingsKeys()
		if !slices.Equal(s, tc.settings) {
			t.Errorf("%s settings = %q, want %q", tc.id, s, tc.settings)
		}
		env := r.settings().Env
		var names []string
		for name := range env {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range tc.env {
			if env[name] == "" || r.envVar(name) != env[name] {
				t.Errorf("%s: %s = %q in settings, %q in the process", tc.id, name, env[name], r.envVar(name))
			}
		}
		if env["CLAUDE_CODE_DISABLE_ADVISOR_TOOL"] != "1" {
			t.Errorf("%s: the built-in advisor is not off", tc.id)
		}
		if !slices.Equal(names, tc.env) {
			t.Errorf("%s variables = %q, want %q", tc.id, names, tc.env)
		}
	}
}

// A running window whose instructions changed since its start is marked; what
// the window changes itself does not count.
// test:window-list-stale-instructions (D-706)
func TestWindowListStaleInstructions(t *testing.T) {
	r := newRig(t)
	note := "- n1: look at it\n"
	r.notes = func() (string, error) { return note, nil }
	r.ok("add", "main")
	r.ok("add", "p0-req")
	r.ok("_exec", "main")
	r.ok("_exec", "p0-req")
	running := `[{"name":"foreman-main"},{"name":"p0-req"}]`
	marked := func(want ...bool) {
		t.Helper()
		r.agents = running
		r.ok("list")
		lines := strings.Split(strings.TrimSpace(r.out.String()), "\n")
		if len(lines) != len(want) {
			t.Fatalf("list:\n%s", r.out.String())
		}
		for i, l := range lines {
			if strings.Contains(l, staleMark) != want[i] {
				t.Errorf("row %d: marked = %v, want %v: %s", i, !want[i], want[i], l)
			}
		}
		r.agents = "[]"
	}
	marked(false, false)

	note = "- n2: another\n"
	r.write(r.win("p0-req", stateFile), "new state\n")
	r.write(filepath.Join(r.win("p0-req", mailboxDir), "1.md"), "mail\n")
	marked(false, false)

	// A new ability changes the skill, and so every window that lists it.
	r.write(filepath.Join(r.home, "windows", "abilities.toml"), "[[ability]]\nname = \"new\"\nwhen = \"w\"\nhow = \"h\"\nwindows = [\"req\"]\n")
	marked(false, true)
	// Only the usage changed, not the short list: the skill counts too.
	r.ok("_exec", "p0-req")
	marked(false, false)
	r.write(filepath.Join(r.home, "windows", "abilities.toml"), "[[ability]]\nname = \"new\"\nwhen = \"w\"\nhow = \"h2\"\nwindows = [\"req\"]\n")
	marked(false, true)

	running = `[{"name":"foreman-main"}]`
	marked(false, false) // not running: nothing to reopen

	// Running without a record: it was started before the record existed.
	running = `[{"name":"foreman-main"},{"name":"p0-req"}]`
	r.ok("_exec", "p0-req")
	if err := os.Remove(r.win("main", "instructions.sha256")); err != nil {
		t.Fatal(err)
	}
	marked(true, false)
}

// `window list --caps` prints which window has which ability.
// test:window-list-caps (D-706)
func TestWindowListCaps(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	r.ok("list", "--caps")
	out := r.out.String()
	rows := map[string][]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Split(l, "|"); len(f) > 3 {
			rows[strings.TrimSpace(f[1])] = []string{strings.TrimSpace(f[2]), strings.TrimSpace(f[3])}
		}
	}
	for name, want := range map[string][]string{
		"能力":           {"main", "p0-req"},
		"prod (诊断器)":   {"有", "有"},
		"agy (Gemini)": {"—", "不可用"},
		"advisor":      {"不可用", "不可用"},
	} {
		if !slices.Equal(rows[name], want) {
			t.Errorf("row %s = %q, want %q:\n%s", name, rows[name], want, out)
		}
	}
}

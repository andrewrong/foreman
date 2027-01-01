package wincap

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/prompts"
)

// The one list of what project windows can do (D-706). The built-in entries
// are below; scripts of one machine are in <home>/windows/abilities.toml, with
// the programs in <home>/windows/tools. A window's startup text, its
// window-abilities skill, `window list` and `window list --caps` are all
// rendered from it.

// Window kinds as abilities name them.
const (
	KindMain = "main"
	KindReq  = "req"
)

// Ability is one entry of the list.
type Ability struct {
	Name     string   `toml:"name"`
	Alias    string   `toml:"alias"`    // what the owner calls it
	When     string   `toml:"when"`     // one line
	How      string   `toml:"how"`      // the usage; {tool} is the script's path
	Replaces string   `toml:"replaces"` // the built-in or older way it stands for
	Ask      string   `toml:"ask"`      // whom to ask when it is not available
	Windows  []string `toml:"windows"`  // KindMain, KindReq; none: both
	Script   string   `toml:"script"`   // file in <home>/windows/tools
	Off      string   `toml:"off"`      // why it cannot be used; "": it can
	// Commands are the foreman subcommands the entry covers.
	Commands []string `toml:"-"`
	// probed marks a built-in entry that opening a window checks for.
	probed bool
}

func (a Ability) label() string {
	if a.Alias != "" {
		return a.Name + " (" + a.Alias + ")"
	}
	return a.Name
}

func (a Ability) in(kind string) bool { return len(a.Windows) == 0 || slices.Contains(a.Windows, kind) }

// Problem is something wrong in the registry: En goes into the window's text,
// Zh to the owner.
type Problem struct{ En, Zh string }

// Facts is what the built-in entries depend on for one window.
type Facts struct {
	Kind    string
	Lean    bool
	Foreman string // the command to run, shell-quoted
	Prod    []prompts.ProdCommand
	// Known says the configuration was read; without it nothing is claimed to
	// be missing.
	Known     bool
	Databases bool   // the project has a registered database
	Agy       bool   // the project has Agy enabled
	Browser   string // the headless shell, "" when not configured
}

// ShellQuote quotes s for a shell line.
func ShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// off is reason when the window is a requirement window known to lack it.
func (f Facts) off(missing bool, reason string) string {
	if f.Known && f.Kind == KindReq && missing {
		return reason
	}
	return ""
}

// Builtin is every ability foreman itself gives, whatever the window.
func Builtin(f Facts) []Ability {
	run := func(args string) string { return "`" + f.Foreman + " " + args + "`" }
	req := []string{KindReq}
	lean := []string{}
	if f.Lean {
		lean = req
	}
	q := ShellQuote(f.Browser)
	browser := "Render and check pages with the headless shell, always with `--no-sandbox` (without it, it crashes):\n`" + q +
		" --no-sandbox --disable-gpu --window-size=<W>,<H> --screenshot=\"$TMPDIR/page.png\" <url>`\n" +
		"Playwright: `chromium.launch({executablePath: " + q + ", args: ['--no-sandbox']})`; several contexts work (no --single-process).\n" +
		"Never start the system Chrome or another browser of /Applications (no `channel: 'chrome'`, no `open -a`): it is refused here, " +
		"and a crashing one pops up on the owner's screen. For a page of a live service use `prod <project> shot`."
	return []Ability{
		{Name: "prod", Alias: "诊断器", Commands: []string{"prod"},
			When: "live evidence: service logs, database rows, local endpoints, page screenshots",
			How:  prompts.ProdHelp(f.Foreman, f.Prod)},
		{Name: "database read", probed: true, Alias: "只读查库", When: "rows of the project's live database (prod sql)",
			How: "Run " + run(`prod <project> sql <db> "<SELECT>"`) + "; " + run("prod <project> list") + " names the databases.",
			Off: f.off(!f.Databases, "no database is registered for this project")},
		{Name: "web", When: "public web: WebFetch and WebSearch work directly; live data of the project still goes through foreman prod",
			How: "Use the WebFetch and WebSearch tools for public pages; if your tool list has no WebFetch, a subagent (Agent tool) has it. Never fetch the live services that way: their logs, rows and endpoints are read with " + run("prod") + "."},
		{Name: "headless browser", probed: true, Windows: req, When: "render your own pages or screenshots with the headless shell, never the system Chrome", How: browser,
			Off: f.off(f.Browser == "", "sandbox.headless_shell is not configured")},
		{Name: "draft", Alias: "投需求", Commands: []string{"draft"}, When: "file a requirement: load the foreman-submit skill first",
			How: "Load /foreman-submit, then run " + run("draft check <file>") + " and " + run("draft submit <file>") + ". Faked samples: " + run("draft fake ... -") + "."},
		{Name: "status", Commands: []string{"status", "req", "runs", "logs"}, When: "where requirements and services stand",
			How: run("status") + "; " + run("req <requirement-id>") + " shows one requirement and whether it is live; " +
				run("runs time <requirement-id>") + " where its time went; " + run("logs <service> --tail 100") + " the keeper's log of a service."},
		{Name: "wait", Alias: "等需求完成", When: "do not poll: a mailbox note comes when it is live, handed off, dropped or rejected; a stop only the owner can decide goes to the owner, not here",
			How: "Do not sleep or loop, in the foreground or in the background. foremand writes to the mailbox of the project's requirement window " +
				"when a requirement goes live, is handed off or is dropped, or its draft is rejected, and wakes an idle window. " +
				"A stop only the owner can decide goes to the owner, not to this window: no note will come. To look once: " + run("req <requirement-id>") + "."},
		{Name: "requirement actions", Commands: []string{"asks", "answer", "continue", "resume", "cancel"},
			When: "retry, cancel or answer a requirement, only when the owner said so here",
			How:  run("asks") + "; " + run("answer <Q-id> <option-id>") + "; " + run("continue <req>") + "; " + run("cancel <req>") + ". Ask the owner before any of them."},
		{Name: "config propose", Alias: "改配置", Commands: []string{"config"}, When: "propose a configuration change the owner approves",
			How: "Ask the owner first. " + run("config propose <service> <key> <value> --reason <text>") + " or " +
				run("config propose-service <name> --file <toml> --reason <text>") + "; " + run("config proposal <id>") + " shows the answer. Only services of this project."},
		{Name: "window messages", Commands: []string{"window", "note"}, When: "reach another window, or leave a note for main",
			How: run("window list") + " shows addresses for SendMessage; " + run(`note "<text>"`) + " when main is not running."},
		{Name: "agy", probed: true, Alias: "Gemini", Windows: req, Commands: []string{"agy"}, When: "a second opinion from another model family (Gemini), like ask-advisor",
			How: run(`agy [-m <model>] "<prompt>"`) + " or " + run("agy - < <file>") + "; foremand runs it and prints the reply. " +
				"The prompt goes to an outside service: write no holdings, amounts, accounts, children's data, names or secrets into it. " +
				"A refusal that names kinds of content means nothing was sent: remove that content and ask again, do not reword or encode it to get it through; other refusals say why.",
			Off: f.off(!f.Agy, "the project has not enabled agy")},
		{Name: "advisor", When: "a second opinion", How: "The built-in advisor tool is disabled in every window.",
			Off: "the built-in advisor is off and no replacement is registered"},
		// D-710: the one plugin skill a lean window is given back, from the
		// pipeline's own text; no plugin is turned on for it.
		{Name: diagnosingSkill, Windows: lean, How: "Load the skill: `/" + diagnosingSkill + "`.",
			When: "a bug whose cause is not obvious, before writing the requirement: reproduce in a copy under $TMPDIR, " +
				"read live evidence with foreman prod, never edit the project; the result goes into the requirement"},
		{Name: "plugin skills", Alias: "tdd and the others", Windows: lean, When: "skills of the plugins installed on this machine",
			How: "Lean windows turn installed plugins off. Follow the method yourself.", Off: "lean windows turn installed plugins off"},
	}
}

// Excluded says why each other foreman subcommand is no ability of a window.
func Excluded() map[string]string {
	return map[string]string{
		"version": "nothing to learn", "daemon": "keeper starts it", "onboard": "the owner and main add projects",
		"keeper": "a window never restarts or deploys", "deploy": "a window never deploys", "restart": "a window never restarts",
		"stop": "a window never stops a service", "start": "a window never starts a service",
		"resume-all": "the owner's action after a global stop", "tier": "the owner's choice of model tier",
		"result": "checks a coder session's result file", "l0": "runs inside pipeline sessions",
		"verify": "a development check", "hook": "git hooks", "ship": "only main changes and ships code",
		"source": "pipeline sessions fetch sources", "quota": "run by the window's status line", "worktree": "main's cleanup",
		"privguard": "the owner's privacy tool", "privacy-ask": "run by foremand", "web": "the web console service",
		"release": "release upkeep", "tools": "tool versions, the owner's",
	}
}

// Set is the abilities of one window.
type Set struct {
	List     []Ability
	Problems []Problem
	foreman  string // Facts.Foreman
}

// Open assembles the set of one window of project: the built-in entries probed
// from the configuration (files only, no program is run) and the local ones.
// Nothing here fails: what is wrong becomes a problem.
func Open(home, project string, f Facts) Set {
	if cfg, err := schema.Load(home); err == nil {
		p := cfg.Projects[project]
		f.Known, f.Databases, f.Agy, f.Browser = true, len(p.Databases) > 0, p.Window.AgyEnabled, cfg.Runtime.Sandbox.HeadlessShell
	}
	local, problems := loadLocal(filepath.Join(home, "windows"))
	builtin := Builtin(f)
	names := map[string]bool{}
	for _, a := range builtin {
		names[a.Name] = true
	}
	var mine []Ability
	replaced := false
	for _, a := range local {
		if names[a.Name] {
			problems = append(problems, Problem{fmt.Sprintf("abilities.toml: %q is a built-in name; the entry is ignored", a.Name),
				fmt.Sprintf("abilities.toml：%q 与内置能力重名，该项忽略", a.Name)})
			continue
		}
		names[a.Name] = true
		if a.in(f.Kind) {
			mine = append(mine, a)
			replaced = replaced || (a.Off == "" && strings.Contains(a.Replaces, "advisor"))
		}
	}
	builtin = slices.DeleteFunc(builtin, func(a Ability) bool {
		// A lean-only entry has an empty list in a full window.
		return (a.Windows != nil && !slices.Contains(a.Windows, f.Kind)) || (a.Name == "advisor" && replaced)
	})
	return Set{List: append(builtin, mine...), Problems: problems, foreman: f.Foreman}
}

// loadLocal reads abilities.toml and compares it with tools/. A key this build
// does not know is reported and the rest of the entry is used, so that a newer
// file and an older foreman still work.
func loadLocal(dir string) (list []Ability, problems []Problem) {
	bad := func(en, zh string, args ...any) {
		problems = append(problems, Problem{fmt.Sprintf(en, args...), fmt.Sprintf(zh, args...)})
	}
	var file struct {
		Ability []Ability `toml:"ability"`
	}
	md, err := toml.DecodeFile(filepath.Join(dir, "abilities.toml"), &file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		bad("abilities.toml cannot be read, so no local ability is listed: %v", "abilities.toml 读不了，本机能力都没有列出：%v", err)
		file.Ability = nil
	default:
		for _, k := range md.Undecoded() {
			bad("abilities.toml: unknown key %s (ignored)", "abilities.toml：未知键 %s（已忽略）", k.String())
		}
	}
	registered := map[string]bool{}
	for i, a := range file.Ability {
		if a.Name == "" || a.When == "" {
			bad("abilities.toml: entry %d has no name or no when; it is ignored", "abilities.toml：第 %d 项缺 name 或 when，忽略", i+1)
			continue
		}
		if a.Script != "" {
			registered[a.Script] = true
			path := filepath.Join(dir, "tools", a.Script)
			if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
				a.Off = "its script " + a.Script + " is missing or not executable"
				bad("%s is registered, but tools/%s is missing or not executable", "%s 已登记，但 tools/%s 不存在或不可执行", a.Name, a.Script)
			}
			a.How = strings.ReplaceAll(a.How, "{tool}", ShellQuote(path))
		}
		list = append(list, a)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return list, problems // which scripts are registered is unknown
	}
	ents, err := os.ReadDir(filepath.Join(dir, "tools"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		bad("tools/ cannot be read: %v", "tools/ 读不了：%v", err)
	}
	for _, e := range ents {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !registered[e.Name()] {
			bad("tools/%s is not registered in abilities.toml, so no window knows it", "tools/%s 没有登记进 abilities.toml，窗口不知道它", e.Name())
		}
	}
	return list, problems
}

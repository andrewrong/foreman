package window

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/ops/wincap"
)

var sessionRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// record is the SessionStart hook: it keeps the id of the running session so
// that `-c` resumes this window's own conversation and no other (D-372).
func record(id string, e Env) error {
	if !validID(id) {
		return fmt.Errorf("窗口名 %q 无效", id)
	}
	var hook struct {
		SessionID string `json:"session_id"`
		Source    string `json:"source"`
	}
	if err := json.NewDecoder(io.LimitReader(e.Stdin, 1<<20)).Decode(&hook); err != nil {
		return fmt.Errorf("hook input: %w", err)
	}
	if !sessionRE.MatchString(hook.SessionID) {
		return fmt.Errorf("hook input: %q is not a session id", hook.SessionID)
	}
	if err := os.WriteFile(filepath.Join(windowDir(e.Home, id), sessionFile), []byte(hook.SessionID+"\n"), 0o600); err != nil {
		return err
	}
	if hook.Source != "compact" && hook.Source != "clear" {
		return nil
	}
	wincap.Forget(liveDir(e, id)) // D-726: only the start's text is left
	return wincap.AddContext(e.Stdout, "SessionStart", update(e, id, wincap.Cap))
}

// recordedSession reads the id back. The window can write the file, so only a
// session id ever reaches the argv.
func recordedSession(home, id string) (string, error) {
	b, err := os.ReadFile(filepath.Join(windowDir(home, id), sessionFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s 还没有记录会话 id，不能用 -c", id)
	}
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if !sessionRE.MatchString(s) {
		return "", fmt.Errorf("%s 记录的会话 id 无效", id)
	}
	return s, nil
}

type claudeSettings struct {
	Inbound string          `json:"crossSessionInbound"`
	Plugins map[string]bool `json:"enabledPlugins"`
}

// readSettings reads one Claude Code settings file; a missing one is empty.
func readSettings(path string) (claudeSettings, error) {
	var s claudeSettings
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func projectSettings(cwd string) []string {
	return []string{filepath.Join(cwd, ".claude", "settings.json"), filepath.Join(cwd, ".claude", "settings.local.json")}
}

// checkHold refuses a project whose settings hold peer messages back: the
// project value overrides the one passed on the command line (D-373).
func checkHold(cwd string) error {
	for _, path := range projectSettings(cwd) {
		s, err := readSettings(path)
		if err != nil {
			return fmt.Errorf("读不了项目设置，不打开：%w", err)
		}
		if s.Inbound == "hold" {
			return fmt.Errorf("%s 里 crossSessionInbound=hold：窗口会收不到其他窗口的消息，先去掉它再打开", path)
		}
	}
	return nil
}

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

// settingsJSON is the value of --settings.
func settingsJSON(e Env, m machine, w Window, env map[string]string) (string, error) {
	hooks := map[string][]hookGroup{"SessionStart": {{Hooks: []hookCommand{
		{Type: "command", Command: selfLine(e, m, "_record "+w.ID)},
	}}}}
	for _, ev := range drainEvents() { // a running window reads its mailbox (D-428)
		hooks[ev] = []hookGroup{{Hooks: []hookCommand{{Type: "command", Command: selfLine(e, m, "_drain "+w.ID)}}}}
	}
	if w.Kind == kindReq { // D-583: large code and logs are read by a subagent
		hooks["PreToolUse"] = []hookGroup{{Matcher: guardMatcher, Hooks: []hookCommand{{Type: "command", Command: selfLine(e, m, "_guard "+w.ID)}}}}
	}
	s := map[string]any{
		"crossSessionInbound": "accept",
		"env":                 env,
		"hooks":               hooks,
		// D-521: every window reports its rate limits to the daemon.
		"statusLine": map[string]string{"type": "command",
			"command": "FOREMAN_HOME=" + shellQuote(e.Home) + " " + shellQuote(m.Foreman) + " quota statusline --window " + w.ID},
	}
	// D-481: lean turns plugins off only; slash commands stay available.
	if w.Profile == "lean" {
		off := map[string]bool{}
		files := append(projectSettings(w.Cwd), filepath.Join(e.UserHome, ".claude", "settings.json"),
			filepath.Join(e.UserHome, ".claude", "settings.local.json"))
		for _, path := range files {
			have, err := readSettings(path)
			if err != nil {
				return "", err
			}
			for name := range have.Plugins {
				off[name] = false
			}
		}
		s["enabledPlugins"] = off
	}
	b, err := json.Marshal(s)
	return string(b), err
}

// abilitySet is the window's part of the one ability list (D-706).
func abilitySet(e Env, m machine, w Window) wincap.Set {
	kind := wincap.KindReq
	if w.Kind == kindDev {
		kind = wincap.KindMain
	}
	return wincap.Open(e.Home, w.Project, wincap.Facts{Kind: kind, Lean: w.Profile == "lean", Foreman: shellQuote(m.Foreman), Prod: e.Prod})
}

// windowText is the standing text and the generated skills of a window.
func windowText(e Env, m machine, w Window) (wincap.Text, error) {
	set, dir := abilitySet(e, m, w), windowDir(e.Home, w.ID)
	r := wincap.Role{ID: w.ID, Project: w.Project, Cwd: w.Cwd, Foreman: shellQuote(m.Foreman), Inbox: filepath.Join(e.Home, "inbox"),
		State: filepath.Join(dir, stateFile), Archive: filepath.Join(dir, archiveDir), OwnFile: filepath.Join(dir, roleFile)}
	if w.Kind == kindReq {
		r.Private = filepath.Join(dir, privateDir)
	}
	prompt, err := set.Prompt(r)
	return wincap.Text{Prompt: prompt, Skills: set.Skills()}, err
}

// withEnv returns environ with the given variables set; drop removes others.
func withEnv(environ []string, set map[string]string, drop func(name string) bool) []string {
	var out []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if _, over := set[name]; !over && !drop(name) {
			out = append(out, kv)
		}
	}
	for _, name := range sortedKeys(set) {
		out = append(out, name+"="+set[name])
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// D-665: every window compacts at this context size, new or resumed.
const autoCompactWindow = "300k"

// fixedFlags are claude's flags of every start of a window, around the values
// of one start.
func fixedFlags(w Window, values ...string) []string {
	flags := append([]string{"--dangerously-skip-permissions", "--name", sessionName(w.ID)}, values...)
	flags = append(flags, "--autocompact", autoCompactWindow)
	// D-376: the development window always starts on Opus with medium effort,
	// fresh or resumed. Requirement windows keep claude's own defaults.
	if w.Kind == kindDev {
		flags = append(flags, "--model", "opus", "--effort", "medium")
	}
	return flags
}

// windowVars are the variables of a window's session and, for a requirement
// window, the directories some of them name.
func windowVars(e Env, w Window) (vars map[string]string, dirs []string) {
	// D-335: the main window reads production as owner-main.
	caller := w.ID
	if w.ID == mainID {
		caller = "owner-main"
	}
	vars = map[string]string{"FOREMAN_ROLE": w.ID, "FOREMAN_CALLER": caller, "FOREMAN_HOME": e.Home}
	maps.Copy(vars, e.ModelEnv) // D-582: the alias mapping; safehouse gets the names through --env-pass
	// D-706: the built-in advisor is off everywhere; a registered ability stands for it.
	vars["CLAUDE_CODE_DISABLE_ADVISOR_TOOL"] = "1"
	if w.Kind == kindDev {
		// D-376: subagents without a model of their own must not inherit Opus.
		vars["CLAUDE_CODE_SUBAGENT_MODEL"] = "sonnet"
	}
	if root := tmpRoot(e); root != "" {
		vars["FOREMAN_TMP_ROOT"] = root // D-514: the project's own short test directories follow tmp_root
	}
	if w.Kind == kindReq {
		dirs = privateVars(e, w.ID, vars)
	}
	return vars, dirs
}

// launchParts is what of a start cannot reach a running window (D-726). The
// release directory a window reads is left out: every release moves it, and the
// home, which holds it, is readable anyway.
func launchParts(e Env, m machine, w Window, settings string) (wincap.Parts, error) {
	sandbox := ""
	if w.Kind == kindReq {
		// The herdr socket is the caller's: `window list` runs elsewhere.
		e.Environ = nil
		profile, shellDir, err := renderProfile(e, m, w)
		if err != nil {
			return nil, err
		}
		dirs := slices.DeleteFunc(readDirs(e, m, w, shellDir), func(d string) bool { return d != e.Home && within(d, e.Home) })
		sandbox = profile + strings.Join(slices.Concat(m.Safehouse, dirs), "\x00")
	}
	return wincap.LaunchParts(settings, sandbox, append(fixedFlags(w), m.Claude, wincap.LoadFlag))
}

// execWindow replaces this process with the window's claude session.
func execWindow(id string, cont bool, e Env) error {
	w, err := load(e.Home, id)
	if err != nil {
		return err
	}
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	running, err := live(e, m, id)
	if err != nil {
		return err
	}
	if running {
		return fmt.Errorf("%s 已在运行（claude agents 里有同名会话），不再打开第二个", id)
	}
	if err := checkHold(w.Cwd); err != nil {
		return err
	}
	syncOnOpen(e, w)
	session := ""
	if cont {
		if session, err = recordedSession(e.Home, id); err != nil {
			return err
		}
	}
	claude, err := e.LookPath(m.Claude)
	if err != nil {
		return err
	}

	text, err := windowText(e, m, w)
	if err != nil {
		return err
	}
	prompt := text.Prompt
	if w.Kind == kindDev && e.Notes != nil {
		prompt += wincap.OpenNotes(e.Notes, shellQuote(m.Foreman))
	}
	box := mailbox(e.Home, id)
	box.Sweep() // the hooks showed these already (D-434)
	mail, err := box.Pending()
	if err != nil {
		return err
	}
	if s := wincap.Section("These notes were left for you while you were not running. Each is shown once; act on them before anything else.", mail); s != "" {
		prompt += "\n" + s
	}
	vars, dirs := windowVars(e, w)
	if w.Kind == kindReq {
		if err := makeDirs(dirs); err != nil {
			return err
		}
		linkSkill(e, w) // D-522: the deployed foreman-submit skill, self-healing at every start
	}
	settings, err := settingsJSON(e, m, w, vars)
	if err != nil {
		return err
	}
	parts, err := launchParts(e, m, w, settings)
	if err != nil {
		return err
	}

	own := []string{"--settings", settings, "--append-system-prompt", prompt}
	own = append(own, wincap.Start(windowDir(e.Home, id), liveDir(e, id), text, parts, e.Stderr)...)
	argv := append([]string{claude}, fixedFlags(w, own...)...)
	if session != "" {
		// D-726: a resume else reuses the prompt recorded at the conversation's start.
		argv = append(argv, "--system-prompt-snapshot", "off", "--resume", session)
	}
	// D-373: the development window is not sandboxed. It ships and deploys, so
	// it reads foreman's data, runs ps and starts sandboxes of its own.
	if w.Kind == kindDev {
		if err := wincap.MarkDelivered(mail); err != nil {
			return err
		}
		return e.Exec(claude, argv, withEnv(miseShimsFirst(e, e.Environ), vars, func(string) bool { return false }), w.Cwd)
	}

	// A requirement window runs under the owner's safehouse with its own profile.
	safehouse, err := e.LookPath(m.Safehouse[0])
	if err != nil {
		return err
	}
	// The sandbox allows writes in these but not creating them (D-577, D-686).
	if err := makePrivate(e.Home, w.ID); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(windowDir(e.Home, w.ID), archiveDir), 0o700); err != nil {
		return err
	}
	profile, shellDir, err := writeProfile(e, m, w)
	if err != nil {
		return err
	}
	wrap := append([]string{safehouse}, m.Safehouse[1:]...)
	wrap = append(wrap, "--add-dirs-ro="+strings.Join(readDirs(e, m, w, shellDir), ":"), "--env-pass="+strings.Join(sortedKeys(vars), ","),
		"--append-profile="+profile, "--")
	argv = append(wrap, argv...)
	// Inside herdr, safehouse opens the herdr socket for what it is told about
	// herdr. A requirement window that reached it could type into any pane.
	env := withEnv(miseShimsFirst(e, e.Environ), vars, func(name string) bool { return strings.HasPrefix(name, "HERDR_") })
	if err := wincap.MarkDelivered(mail); err != nil {
		return err
	}
	announceSession(e, m, w, session)
	return e.Exec(safehouse, argv, env, w.Cwd)
}

// readDirs lists what a requirement window may read besides its own project:
// the foreman home, the foreman release directory, the headless shell's
// directory when configured (D-524), the machine's read_dirs and this window's
// own read_dirs (D-585). Missing ones are left out.
func readDirs(e Env, m machine, w Window, shellDir string) []string {
	var ro []string
	for _, d := range append([]string{e.Home, filepath.Dir(resolve(m.Foreman)), shellDir}, append(slices.Clone(m.ReadDirs), w.ReadDirs...)...) {
		if d == "" {
			continue
		}
		if _, err := os.Stat(d); err == nil {
			ro = append(ro, resolve(d))
		}
	}
	return ro
}

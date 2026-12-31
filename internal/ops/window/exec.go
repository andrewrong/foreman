package window

import (
	_ "embed"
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

// The generic role text of every window; role.md adds what is specific to one.
//
//go:embed role.md
var genericRole string

var sessionRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// record is the SessionStart hook: it keeps the id of the running session so
// that `-c` resumes this window's own conversation and no other (D-372).
func record(id string, e Env) error {
	if !validID(id) {
		return fmt.Errorf("窗口名 %q 无效", id)
	}
	var hook struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(io.LimitReader(e.Stdin, 1<<20)).Decode(&hook); err != nil {
		return fmt.Errorf("hook input: %w", err)
	}
	if !sessionRE.MatchString(hook.SessionID) {
		return fmt.Errorf("hook input: %q is not a session id", hook.SessionID)
	}
	return os.WriteFile(filepath.Join(windowDir(e.Home, id), sessionFile), []byte(hook.SessionID+"\n"), 0o600)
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

// rolePrompt is the standing text of a window: the generic rules with its
// ability list, its own role.md, and nothing that changes while it runs.
func rolePrompt(e Env, m machine, w Window, abilities string) (string, error) {
	dir := windowDir(e.Home, w.ID)
	own, err := os.ReadFile(filepath.Join(dir, roleFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	private := ""
	if w.Kind == kindReq { // D-686
		private = "\n" + filepath.Join(dir, privateDir) + " holds this project's private documents (old design notes,\n" +
			"personal notes). Never copy them into the repository, a commit, a draft's text or a pull request.\n"
	}
	text := strings.NewReplacer(
		"{private}", private,
		"{id}", w.ID, "{kind}", map[string]string{kindDev: "development", kindReq: "requirement"}[w.Kind],
		"{project}", w.Project, "{cwd}", w.Cwd, "{state}", filepath.Join(dir, stateFile),
		"{archive}", filepath.Join(dir, archiveDir),
		"{abilities}", abilities, "{foreman}", shellQuote(m.Foreman), "{inbox}", filepath.Join(e.Home, "inbox"),
	).Replace(genericRole)
	if s := strings.TrimSpace(string(own)); s != "" {
		text += "\n## This project\n\n" + s + "\n"
	}
	return text, nil
}

// abilitySet is the window's part of the one ability list (D-706).
func abilitySet(e Env, m machine, w Window) wincap.Set {
	kind := wincap.KindReq
	if w.Kind == kindDev {
		kind = wincap.KindMain
	}
	return wincap.Open(e.Home, w.Project, wincap.Facts{Kind: kind, Lean: w.Profile == "lean", Foreman: shellQuote(m.Foreman), Prod: e.Prod})
}

// instructions are the standing text and the generated skills; mark is both
// with the binary's path, which every release moves, taken out.
func instructions(e Env, m machine, w Window) (prompt string, skills wincap.Skills, mark string, err error) {
	set := abilitySet(e, m, w)
	if prompt, err = rolePrompt(e, m, w, set.ShortList()); err != nil {
		return "", nil, "", err
	}
	skills = set.Skills()
	return prompt, skills, strings.ReplaceAll(prompt+skills.Text(), shellQuote(m.Foreman), "foreman") + wincap.LoadFlag, nil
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

	// D-335: the main window reads production as owner-main.
	caller := id
	if id == mainID {
		caller = "owner-main"
	}
	vars := map[string]string{"FOREMAN_ROLE": id, "FOREMAN_CALLER": caller, "FOREMAN_HOME": e.Home}
	maps.Copy(vars, e.ModelEnv) // D-582: the alias mapping; safehouse gets the names through --env-pass
	prompt, skills, mark, err := instructions(e, m, w)
	if err != nil {
		return err
	}
	if w.Kind == kindDev && e.Notes != nil {
		prompt += openNotesSection(e.Notes, m)
	}
	// D-706: the built-in advisor is off everywhere; a registered ability stands for it.
	vars["CLAUDE_CODE_DISABLE_ADVISOR_TOOL"] = "1"
	sweep(e.Home, id) // the hooks showed these already (D-434)
	mail, err := pending(e.Home, id)
	if err != nil {
		return err
	}
	prompt += mailboxSection(mail)
	if w.Kind == kindDev {
		// D-376: subagents without a model of their own must not inherit Opus.
		vars["CLAUDE_CODE_SUBAGENT_MODEL"] = "sonnet"
	}
	if root := tmpRoot(e); root != "" {
		vars["FOREMAN_TMP_ROOT"] = root // D-514: the project's own short test directories follow tmp_root
	}
	if w.Kind == kindReq {
		if err := usePrivateDirs(e, id, vars); err != nil {
			return err
		}
		linkSkill(e, w) // D-522: the deployed foreman-submit skill, self-healing at every start
	}
	settings, err := settingsJSON(e, m, w, vars)
	if err != nil {
		return err
	}

	argv := []string{claude, "--dangerously-skip-permissions", "--name", sessionName(id), "--settings", settings,
		"--append-system-prompt", prompt}
	argv = append(argv, wincap.Start(windowDir(e.Home, id), skills, mark, e.Stderr)...)
	argv = append(argv, "--autocompact", autoCompactWindow)
	// D-376: the development window always starts on Opus with medium effort,
	// fresh or resumed. Requirement windows keep claude's own defaults.
	if w.Kind == kindDev {
		argv = append(argv, "--model", "opus", "--effort", "medium")
	}
	if session != "" {
		argv = append(argv, "--resume", session)
	}
	// D-373: the development window is not sandboxed. It ships and deploys, so
	// it reads foreman's data, runs ps and starts sandboxes of its own.
	if w.Kind == kindDev {
		if err := markDelivered(mail); err != nil {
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
	if err := markDelivered(mail); err != nil {
		return err
	}
	announceSession(e, m, w, session)
	return e.Exec(safehouse, argv, env, w.Cwd)
}

// openNotesSection is what main is shown at every start, fresh or -c: the notes
// other windows left while it was closed (D-378). An unreadable list does not
// stop the window; main is told to look itself.
func openNotesSection(notes func() (string, error), m machine) string {
	list, err := notes()
	switch {
	case err != nil:
		return "\n## Open notes\n\nThe open notes could not be read (" + err.Error() + "). " +
			"Run `" + shellQuote(m.Foreman) + " note list` yourself before anything else.\n"
	case strings.TrimSpace(list) == "":
		return ""
	}
	return "\n## Open notes\n\nOther windows left these notes while you were closed. Handle them first, then run `" +
		shellQuote(m.Foreman) + " note done <id>` for each one finished.\n\n" + list + "\n"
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

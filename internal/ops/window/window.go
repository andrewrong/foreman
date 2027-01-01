// Package window is `foreman window` (D-372, D-373): the owner's project windows.
// A window is one interactive claude session in a herdr tab labelled with its id. The
// session has the same name, except the dev window's (sessionName).
package window

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops/wincap"
	"github.com/andrewrong/foreman/prompts"
)

// Env is the process boundary of the command: everything it reads from or does
// to the machine outside its own files.
type Env struct {
	Home string // FOREMAN_HOME
	// Fetch fetches a project directory's origin with the credential of the
	// project's repository repo (D-647); done false leaves the fetch to the
	// plain git, as does nil. Injected because ops may not import workspace or
	// secrets.
	Fetch func(ctx context.Context, repo, dir, branch string) (done bool, err error)
	// TmpRoot is runtime.toml tmp_root, resolved (D-514): where a requirement
	// window's private TMPDIR lives; "" or a missing directory means /tmp.
	TmpRoot string
	// ModelEnv is runtime.toml [models] as the variables claude reads (D-582):
	// every window's claude gets them; nil sets none.
	ModelEnv map[string]string
	UserHome string
	Exe      string // the running foreman binary
	Cwd      string
	Environ  []string
	// Socket returns the daemon socket of a FOREMAN_HOME. It is injected
	// because ops may not import api.
	Socket func(home string) string
	// Notes returns the daemon's open main notes, formatted; "" when none.
	// Injected because ops may not import api or store (D-378).
	Notes func() (string, error)
	// Prod overrides the foreman prod subcommands shown in a window's rules;
	// nil means prompts.DefaultProdCommands (tests only).
	Prod     []prompts.ProdCommand
	LookPath func(name string) (string, error)
	Output   func(name string, args ...string) ([]byte, error)
	Exec     func(path string, argv, env []string, dir string) error
	// Start launches a detached process that outlives this one (D-419); Clock
	// paces its polling (nil: the real clock).
	Start func(path string, argv, env []string, dir string) error
	// Pid is this process; it stays the window's pid through the exec chain, so
	// the session follower ends with the window (D-517). Alive tells whether a
	// pid still runs.
	Pid    int
	Alive  func(pid int) bool
	Clock  clock.Clock
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Logf is the logger of the process: foremand's in the daemon. Nil: Stderr (D-457).
	Logf func(format string, args ...any)
}

// Usage is the usage line of `foreman window`.
const Usage = "usage: foreman window add <id> [--cwd <dir>] [--kind req|dev] [--project <p>] [--title <t>] [--profile lean|full] | window <id> [-c] | window note <id> <text|-> | window list [--caps]"

var errUsage = errors.New(Usage)

// Main runs one `foreman window` command and returns the exit code.
func Main(args []string, e Env) int {
	if len(args) > 0 && args[0] == "_guard" { // D-583: its exit code is the verdict, 2 blocks
		if len(args) != 2 || !filepath.IsAbs(e.Home) {
			fmt.Fprintln(e.Stderr, "[guard] bad hook call, failing closed")
			return 2
		}
		e.Home = resolve(e.Home)
		return readGuard(args[1], e)
	}
	err := dispatch(args, e)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprintln(e.Stderr, err)
		return 2
	}
	fmt.Fprintf(e.Stderr, "foreman window: %v\n", err)
	return 1
}

func dispatch(args []string, e Env) error {
	if len(args) == 0 {
		return errUsage
	}
	if !filepath.IsAbs(e.Home) {
		return errors.New("FOREMAN_HOME 未设置或不是绝对路径")
	}
	e.Home = resolve(e.Home)
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "add":
		return add(rest, e)
	case "note":
		return noteCmd(rest, e)
	case "list":
		switch {
		case len(rest) == 0:
			return list(e)
		case len(rest) == 1 && rest[0] == "--caps":
			return caps(e)
		}
		return errUsage
	case "_report":
		if len(rest) != 4 {
			return errUsage
		}
		return followSession(rest[0], rest[1], rest[2], rest[3], e)
	case "_drain":
		if len(rest) != 1 {
			return errUsage
		}
		return drain(rest[0], e)
	case "_exec", "_record":
		if len(rest) == 0 {
			return errUsage
		}
		if cmd == "_record" {
			return record(rest[0], e)
		}
		cont, err := continueFlag(rest[1:])
		if err != nil {
			return err
		}
		return execWindow(rest[0], cont, e)
	}
	cont, err := continueFlag(rest)
	if err != nil {
		return err
	}
	return open(cmd, cont, e)
}

func continueFlag(args []string) (bool, error) {
	switch {
	case len(args) == 0:
		return false, nil
	case len(args) == 1 && (args[0] == "-c" || args[0] == "--continue"):
		return true, nil
	}
	return false, errUsage
}

func add(args []string, e Env) error {
	if len(args) == 0 {
		return errUsage
	}
	id := args[0]
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	w := Window{ID: id}
	fs.StringVar(&w.Cwd, "cwd", "", "")
	fs.StringVar(&w.Kind, "kind", kindOf(id), "")
	fs.StringVar(&w.Project, "project", id, "")
	fs.StringVar(&w.Title, "title", id, "")
	fs.StringVar(&w.Profile, "profile", "", "")
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
		return errUsage
	}
	if !validID(id) {
		return fmt.Errorf("窗口名 %q 无效：只用小写字母、数字、- 和 _，最长 32 个，且不能是子命令名", id)
	}
	// One dev window only (D-372), and it is the one called main.
	if w.Kind != kindOf(id) {
		return fmt.Errorf("开发窗口只有 %s 一个，其他窗口都是需求窗口（D-372）", mainID)
	}
	if w.Profile == "" {
		w.Profile = map[string]string{kindDev: "full", kindReq: "lean"}[w.Kind]
	}
	if w.Profile != "lean" && w.Profile != "full" {
		return errUsage
	}
	switch {
	case w.Cwd == "" && w.Kind == kindDev:
		w.Cwd = e.Cwd // the dev window runs in the foreman checkout it is added from
	case w.Cwd == "":
		repo, err := projectRepo(e, w.Project)
		if err != nil {
			return err
		}
		w.Cwd = repo
	case !filepath.IsAbs(w.Cwd):
		w.Cwd = filepath.Join(e.Cwd, w.Cwd)
	}
	w.Cwd = resolve(w.Cwd)
	if within(resolve(e.UserHome), w.Cwd) {
		return fmt.Errorf("%s 是用户主目录或它的上级，不能作为窗口目录", w.Cwd)
	}
	if err := create(e, w); err != nil {
		return err
	}
	dir := windowDir(e.Home, id)
	fmt.Fprintf(e.Stdout, "已创建窗口 %s（%s），目录 %s\n项目说明写在 %s\n打开：foreman window %s\n",
		id, w.Kind, w.Cwd, filepath.Join(dir, roleFile), id)
	return nil
}

// projectRepo is the repo_path of a project's config (D-482): a requirement
// window works in the project's code, never in whatever directory the command
// happens to run in.
func projectRepo(e Env, project string) (string, error) {
	cfg, err := schema.Load(e.Home)
	if err != nil {
		return "", fmt.Errorf("读不了配置，无法确定项目 %s 的代码目录：%w", project, err)
	}
	p, ok := cfg.Projects[project]
	if !ok {
		return "", fmt.Errorf("项目 %s 没有配置（config/projects/%s.toml），不知道代码目录：请用 --cwd 指定，或先创建项目配置", project, project)
	}
	return p.RepoPath, nil
}

func list(e Env) error {
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	ws, err := windows(e.Home)
	if err != nil {
		return err
	}
	as, asErr := agents(e, m)
	if asErr != nil {
		fmt.Fprintf(e.Stderr, "foreman window: 状态未知：%v\n", asErr)
	}
	sets := make([]wincap.Set, len(ws))
	for i, w := range ws {
		sets[i] = abilitySet(e, m, w)
		address, status := sessionName(w.ID), "未运行"
		if asErr != nil {
			status = "未知"
		}
		if i := slices.IndexFunc(as, func(a agent) bool { return a.Name == address }); i >= 0 {
			status = "运行中"
			if s := strings.TrimSpace(as[i].Status + " " + as[i].State); s != "" {
				status += "(" + s + ")"
			}
		}
		waiting, err := mailbox(e.Home, w.ID).Pending()
		if err != nil {
			return err
		}
		stale := ""
		if strings.HasPrefix(status, "运行中") { // D-706, D-726
			vars, _ := windowVars(e, w)
			settings, err := settingsJSON(e, m, w, vars)
			var parts wincap.Parts
			if err == nil {
				parts, err = launchParts(e, m, w, settings)
			}
			if err == nil {
				stale = wincap.Restart(windowDir(e.Home, w.ID), parts)
			}
			stale += wincap.Failure(liveDir(e, w.ID))
		}
		fmt.Fprintf(e.Stdout, "%-14s %-4s %-18s %-14s %s  留言 %d%s\n", w.ID, w.Kind, "to="+address, status, w.Cwd, len(waiting), stale+sets[i].Missing())
	}
	fmt.Fprint(e.Stdout, wincap.ProblemLines(sets))
	return nil
}

// RefreshText is foremand's tick for what running windows read (D-726): it
// brings the ability skills up to date, for a sandboxed window may not write its
// own, and tells windows without the live hook through their mailbox.
func RefreshText(e Env) error {
	e.Home = resolve(e.Home)
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	ws, err := windows(e.Home)
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range ws {
		errs = append(errs, refreshText(e, m, w))
	}
	return errors.Join(errs...)
}

func refreshText(e Env, m machine, w Window) error {
	dir := windowDir(e.Home, w.ID)
	now, err := windowText(e, m, w)
	if err != nil {
		return err
	}
	if err := wincap.Refresh(dir, now.Skills); err != nil {
		return err
	}
	note, told, err := wincap.Notice(dir, now)
	if err != nil || note == "" {
		return err
	}
	// A window that is not running gets the text with its next start.
	if running, err := live(e, m, w.ID); err != nil || !running {
		return err
	}
	if err := leave(e, w.ID, note); err != nil {
		return err
	}
	return told()
}

// caps prints which window has which ability (D-706).
func caps(e Env) error {
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	ws, err := windows(e.Home)
	if err != nil {
		return err
	}
	ids := make([]string, len(ws))
	sets := make([]wincap.Set, len(ws))
	for i, w := range ws {
		ids[i], sets[i] = w.ID, abilitySet(e, m, w)
	}
	fmt.Fprint(e.Stdout, wincap.Table(ids, sets))
	return nil
}

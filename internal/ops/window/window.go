// Package window is `foreman window` (D-372, D-373): the owner's project windows.
// A window is one interactive claude session in a herdr tab, named by its id.
package window

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// Env is the process boundary of the command: everything it reads from or does
// to the machine outside its own files.
type Env struct {
	Home     string // FOREMAN_HOME
	UserHome string
	Exe      string // the running foreman binary
	Cwd      string
	Environ  []string
	// Socket returns the daemon socket of a FOREMAN_HOME. It is injected
	// because ops may not import api.
	Socket   func(home string) string
	LookPath func(name string) (string, error)
	Output   func(name string, args ...string) ([]byte, error)
	Exec     func(path string, argv, env []string, dir string) error
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
}

// Usage is the usage line of `foreman window`.
const Usage = "usage: foreman window add <id> [--cwd <dir>] [--kind req|dev] [--project <p>] [--title <t>] [--profile lean|full] | window <id> [-c] | window list"

var errUsage = errors.New(Usage)

// Main runs one `foreman window` command and returns the exit code.
func Main(args []string, e Env) int {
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
	case "list":
		if len(rest) != 0 {
			return errUsage
		}
		return list(e)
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
	fs.StringVar(&w.Cwd, "cwd", e.Cwd, "")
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
	if !filepath.IsAbs(w.Cwd) {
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

type agent struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	State  string `json:"state"`
}

// agents asks claude which sessions are running. herdr's agent status is stale
// and is never used for this (D-373).
func agents(e Env, m machine) ([]agent, error) {
	claude, err := e.LookPath(m.Claude)
	if err != nil {
		return nil, err
	}
	out, err := e.Output(claude, "agents", "--json")
	if err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	var as []agent
	if err := json.Unmarshal(out, &as); err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	return as, nil
}

func live(e Env, m machine, id string) (bool, error) {
	as, err := agents(e, m)
	if err != nil {
		return false, fmt.Errorf("无法确认 %s 是否已在运行，不打开：%w", id, err)
	}
	return slices.ContainsFunc(as, func(a agent) bool { return a.Name == id }), nil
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
	for _, w := range ws {
		status := "未运行"
		if asErr != nil {
			status = "未知"
		}
		if i := slices.IndexFunc(as, func(a agent) bool { return a.Name == w.ID }); i >= 0 {
			status = strings.TrimSpace(as[i].Status + " " + as[i].State)
		}
		fmt.Fprintf(e.Stdout, "%-14s %-4s %-8s %s\n", w.ID, w.Kind, status, w.Cwd)
	}
	return nil
}

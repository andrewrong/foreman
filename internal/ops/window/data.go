package window

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/andrewrong/foreman/internal/ops/wincap"
)

const (
	mainID = "main"
	// mainSession is the dev window's claude session name (D-375): SendMessage
	// reserves to="main" for the caller's own conversation.
	mainSession = "foreman-main"
	kindDev     = "dev"
	kindReq     = "req"

	windowsDir  = "windows"
	windowFile  = "window.toml"
	roleFile    = "role.md"
	stateFile   = "state.md"
	sessionFile = "session"
	profileFile = "profile.sb"
	// privateDir holds the project's private documents, for one requirement
	// window only (D-686). Nothing deletes it.
	privateDir  = "private"
	machineFile = "config.toml"
)

// Window is $FOREMAN_HOME/windows/<id>/window.toml.
type Window struct {
	ID      string `toml:"-"`
	Kind    string `toml:"kind"`
	Cwd     string `toml:"cwd"`
	Project string `toml:"project"`
	Title   string `toml:"title"`
	Profile string `toml:"profile"`
	// ReadDirs are extra directories only this requirement window may read,
	// added to the machine list (D-585). Hand-edited; missing ones are skipped.
	ReadDirs []string `toml:"read_dirs,omitempty"`
}

// machine is $FOREMAN_HOME/windows/config.toml: what differs between machines.
// A requirement window cannot write it.
type machine struct {
	Claude     string   `toml:"claude"`
	Safehouse  []string `toml:"safehouse"` // command and its flags
	Herdr      string   `toml:"herdr"`
	Foreman    string   `toml:"foreman"`   // binary the hook and _exec run
	ReadDirs   []string `toml:"read_dirs"` // extra directories a window may read
	DenyRead   []string `toml:"deny_read"` // credential files and directories
	AnchorTabs []string `toml:"anchor_tabs"`
}

func loadMachine(e Env) (machine, error) {
	m := machine{Claude: "claude", Safehouse: []string{"safehouse"}, Herdr: "herdr",
		Foreman: e.Exe, AnchorTabs: []string{mainID, "主会话"}}
	path := filepath.Join(e.Home, windowsDir, machineFile)
	md, err := toml.DecodeFile(path, &m)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return m, fmt.Errorf("%s: %w", path, err)
	case len(md.Undecoded()) > 0:
		return m, fmt.Errorf("%s: unknown key %s", path, md.Undecoded()[0])
	case len(m.Safehouse) == 0:
		return m, fmt.Errorf("%s: safehouse is empty", path)
	}
	m.Foreman = wincap.CurrentForeman(e.Home, m.Foreman) // D-726
	return m, nil
}

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// An id is no subcommand, and gives no address (sessionName) that is taken:
// the dev window's, or one SendMessage keeps for itself ("team-lead"; "main"
// is the dev window's id, whose address differs).
func validID(id string) bool {
	return idRE.MatchString(id) && !slices.Contains([]string{"add", "list", "note", "help", "tools", mainSession, "team-lead"}, id)
}

// sessionName is the address of window id, derived from the id alone so that
// no restart changes it: what --name sets, what `claude agents` lists and what
// another window sends to.
func sessionName(id string) string {
	if id == mainID {
		return mainSession
	}
	return id
}

func kindOf(id string) string {
	if id == mainID {
		return kindDev
	}
	return kindReq
}

func windowDir(home, id string) string { return filepath.Join(home, windowsDir, id) }

func load(home, id string) (Window, error) {
	w := Window{ID: id}
	if !validID(id) {
		return w, fmt.Errorf("窗口名 %q 无效", id)
	}
	_, err := toml.DecodeFile(filepath.Join(windowDir(home, id), windowFile), &w)
	if errors.Is(err, fs.ErrNotExist) {
		return w, fmt.Errorf("没有窗口 %s，先运行 foreman window add %s", id, id)
	}
	if err != nil {
		return w, err
	}
	// The kind decides whether the window is sandboxed: the name fixes it.
	if w.Kind != kindOf(id) || !filepath.IsAbs(w.Cwd) {
		return w, fmt.Errorf("窗口 %s 的 %s 无效（kind 应为 %s，cwd 应为绝对路径）", id, windowFile, kindOf(id))
	}
	return w, nil
}

// makePrivate creates a requirement window's private directory when it is missing.
func makePrivate(home, id string) error {
	return os.MkdirAll(filepath.Join(windowDir(home, id), privateDir), 0o700)
}

// create writes a new window's files and never overwrites an existing window.
func create(e Env, w Window) error {
	dir := windowDir(e.Home, w.ID)
	if _, err := os.Stat(filepath.Join(dir, windowFile)); err == nil {
		return fmt.Errorf("窗口 %s 已存在：%s", w.ID, dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if w.Kind == kindReq {
		if err := makePrivate(e.Home, w.ID); err != nil {
			return err
		}
	}
	var b strings.Builder
	if err := toml.NewEncoder(&b).Encode(w); err != nil {
		return err
	}
	for _, f := range []struct{ name, content string }{
		{roleFile, ""}, {stateFile, ""}, {windowFile, b.String()},
	} {
		path := filepath.Join(dir, f.name)
		// An existing role or state file (copied over from the old scripts) is kept.
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.WriteFile(path, []byte(f.content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func windows(home string) ([]Window, error) {
	ents, err := os.ReadDir(filepath.Join(home, windowsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ws []Window
	for _, ent := range ents {
		if !ent.IsDir() || !validID(ent.Name()) {
			continue
		}
		w, err := load(home, ent.Name())
		if err != nil {
			return nil, err
		}
		ws = append(ws, w)
	}
	return ws, nil
}

// resolve follows symlinks in the part of p that exists: the OS sandbox matches
// real paths.
func resolve(p string) string {
	if p == "" {
		return p
	}
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if dir := filepath.Dir(p); dir != p {
		return filepath.Join(resolve(dir), filepath.Base(p))
	}
	return p
}

// within reports whether p is dir or lies inside it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

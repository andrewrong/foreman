package window

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The mailbox of a window (D-387): notes for a window that is not running, which
// SendMessage cannot reach. A note is a file under windows/<id>/mailbox/; the
// next start of the window puts every pending note into its prompt and moves
// each to delivered/, so a note is shown once.
const (
	mailboxDir   = "mailbox"
	deliveredDir = "delivered"
	noteExt      = ".note"
	seenFile     = "mailbox.seen"  // highest note number a hook showed (D-434)
	archiveDir   = "state-archive" // old state.md history the window may write (D-577)
	maxNoteBytes = 64 << 10
	ownerCaller  = "owner"
	callerEnv    = "FOREMAN_CALLER"
)

type note struct {
	path string
	from string
	at   string
	text string
}

func callerOf(environ []string) string {
	for _, kv := range slices.Backward(environ) {
		if v, ok := strings.CutPrefix(kv, callerEnv+"="); ok {
			if v = strings.Join(strings.Fields(v), "-"); v != "" {
				return v
			}
		}
	}
	return ownerCaller
}

// leave stores one note for window id. The file is made exclusively, so two
// notes left at once cannot take the same number.
func leave(e Env, id, text string) error {
	dir := filepath.Join(windowDir(e.Home, id), mailboxDir)
	if err := os.MkdirAll(filepath.Join(dir, deliveredDir), 0o700); err != nil {
		return err
	}
	sweep(e.Home, id) // outside any sandbox here: file what the hooks showed
	n, err := lastNumber(dir)
	if err != nil {
		return err
	}
	body := "from: " + callerOf(e.Environ) + "\n\n" + text + "\n"
	for range 100 {
		n++
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%06d%s", n, noteExt)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, werr := f.WriteString(body)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		return werr
	}
	return errors.New("留言箱写入冲突，请重试")
}

// lastNumber is the highest note number, pending or delivered.
func lastNumber(dir string) (int, error) {
	last := 0
	for _, d := range []string{dir, filepath.Join(dir, deliveredDir)} {
		ents, err := os.ReadDir(d)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
		for _, ent := range ents {
			if v, err := strconv.Atoi(strings.TrimSuffix(ent.Name(), noteExt)); err == nil && !ent.IsDir() {
				last = max(last, v)
			}
		}
	}
	return last, nil
}

// noteNumber is the number in the name of a note file.
func noteNumber(name string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSuffix(name, noteExt))
	return v, err == nil && strings.HasSuffix(name, noteExt)
}

// seen is the highest note number a hook showed window id. The hook runs in the
// window's sandbox, which cannot move a note out of the mailbox, so it records
// the number in a file the sandbox may write (D-434).
func seen(home, id string) int {
	b, err := os.ReadFile(filepath.Join(windowDir(home, id), seenFile))
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return v
}

// markSeen records that the hook showed ns.
func markSeen(home, id string, ns []note) error {
	top := seen(home, id)
	for _, n := range ns {
		if v, ok := noteNumber(filepath.Base(n.path)); ok {
			top = max(top, v)
		}
	}
	return os.WriteFile(filepath.Join(windowDir(home, id), seenFile), []byte(strconv.Itoa(top)+"\n"), 0o600)
}

// sweep moves the notes a hook showed to delivered/. Best effort: it only works
// outside the sandbox, and a note that stays is not shown again anyway.
func sweep(home, id string) {
	if ns, err := notes(home, id); err == nil {
		_ = markDelivered(shownBy(ns, home, id, true))
	}
}

func shownBy(ns []note, home, id string, shown bool) []note {
	top := seen(home, id)
	return slices.DeleteFunc(slices.Clone(ns), func(n note) bool {
		v, _ := noteNumber(filepath.Base(n.path))
		return (v <= top) != shown
	})
}

// pending lists the notes not yet shown to window id, oldest first.
func pending(home, id string) ([]note, error) {
	ns, err := notes(home, id)
	return shownBy(ns, home, id, false), err
}

// notes lists the notes in the mailbox of window id, shown or not.
func notes(home, id string) ([]note, error) {
	dir := filepath.Join(windowDir(home, id), mailboxDir)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []note
	for _, ent := range ents { // sorted by name; the names are numbers of one width
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), noteExt) {
			continue
		}
		path := filepath.Join(dir, ent.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		n := note{path: path, from: "?", text: strings.TrimSpace(string(b))}
		if head, rest, ok := strings.Cut(string(b), "\n\n"); ok {
			n.from, n.text = strings.TrimSpace(strings.TrimPrefix(head, "from: ")), strings.TrimSpace(rest)
		}
		if info, err := ent.Info(); err == nil {
			n.at = info.ModTime().Local().Format("2006-01-02 15:04")
		}
		out = append(out, n)
	}
	return out, nil
}

// markDelivered moves the notes to delivered/, so they are shown once.
func markDelivered(ns []note) error {
	for _, n := range ns {
		if err := os.Rename(n.path, filepath.Join(filepath.Dir(n.path), deliveredDir, filepath.Base(n.path))); err != nil {
			return err
		}
	}
	return nil
}

// mailboxSection is what a window is shown at every start, fresh or -c.
func mailboxSection(ns []note) string {
	if len(ns) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Mailbox\n\nThese notes were left for you while you were not running. Each is shown once; act on them before anything else.\n")
	for i, n := range ns {
		fmt.Fprintf(&b, "\n### Note %d, from %s, %s\n\n%s\n", i+1, n.from, n.at, n.text)
	}
	return b.String()
}

// noteCmd is `foreman window note <id> <text|->`.
func noteCmd(args []string, e Env) error {
	if len(args) != 2 {
		return errUsage
	}
	id, text := args[0], args[1]
	if _, err := load(e.Home, id); err != nil {
		return err
	}
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(e.Stdin, maxNoteBytes+1))
		if err != nil {
			return err
		}
		text = string(b)
	}
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("留言内容是空的")
	}
	if len(text) > maxNoteBytes {
		return fmt.Errorf("留言太长（上限 %d 字节）", maxNoteBytes)
	}
	if err := leave(e, id, text); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "已给窗口 %s 留言，它下次启动时会收到\n", id)
	return nil
}

// LeaveForProject leaves text as a note for every requirement window of project
// and returns their ids; none is not an error. foremand uses it (D-421: a sandboxed
// window cannot write the mailbox, so foreman answer asks the daemon) to tell a
// project's window what was decided in its name (D-387).
func LeaveForProject(e Env, project, text string) ([]string, error) {
	ws, err := windows(e.Home)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, w := range ws {
		if w.Kind != kindReq || w.Project != project {
			continue
		}
		if err := leave(e, w.ID, text); err != nil {
			return ids, err
		}
		ids = append(ids, w.ID)
	}
	return ids, nil
}

// ProjectOf is the project of requirement window id, read from the registry:
// the daemon trusts it, not the caller's word (D-426). A development window, a
// window without a project and an unknown name have none.
func ProjectOf(home, id string) (string, error) {
	w, err := load(home, id)
	switch {
	case err != nil:
		return "", err
	case w.Kind != kindReq || w.Project == "":
		return "", fmt.Errorf("窗口 %s 不是带项目的需求窗口", id)
	}
	return w.Project, nil
}

package wincap

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The mailbox of a window (D-387): notes for a session, which it is shown at its
// next start or by its hooks (D-428). A note is a file under mailbox/ of the
// window directory, moved to delivered/ once shown.
const (
	MailboxDir   = "mailbox"
	DeliveredDir = "delivered"
	SeenFile     = "mailbox.seen" // highest note number a hook showed (D-434)
	noteExt      = ".note"
)

// Mailbox is the one of the window whose directory it is.
type Mailbox string

// Note is one note of a mailbox.
type Note struct{ path, from, at, text string }

// Leave stores one note. The file is made exclusively, so two notes left at
// once cannot take the same number.
func (m Mailbox) Leave(from, text string) error {
	dir := filepath.Join(string(m), MailboxDir)
	if err := os.MkdirAll(filepath.Join(dir, DeliveredDir), 0o700); err != nil {
		return err
	}
	m.Sweep() // outside any sandbox here: file what the hooks showed
	n, err := lastNumber(dir)
	if err != nil {
		return err
	}
	body := "from: " + from + "\n\n" + text + "\n"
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
	for _, d := range []string{dir, filepath.Join(dir, DeliveredDir)} {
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

// number is the number in the name of the note's file.
func (n Note) number() (int, bool) {
	name := filepath.Base(n.path)
	v, err := strconv.Atoi(strings.TrimSuffix(name, noteExt))
	return v, err == nil && strings.HasSuffix(name, noteExt)
}

// seen is the highest note number a hook showed. The hook runs in the window's
// sandbox, which cannot move a note out of the mailbox, so it records the
// number in a file the sandbox may write (D-434).
func (m Mailbox) seen() int {
	b, err := os.ReadFile(filepath.Join(string(m), SeenFile))
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return v
}

// MarkSeen records that a hook showed ns.
func (m Mailbox) MarkSeen(ns []Note) error {
	top := m.seen()
	for _, n := range ns {
		if v, ok := n.number(); ok {
			top = max(top, v)
		}
	}
	return os.WriteFile(filepath.Join(string(m), SeenFile), []byte(strconv.Itoa(top)+"\n"), 0o600)
}

// Sweep moves the notes a hook showed to delivered/. Best effort: it only works
// outside the sandbox, and a note that stays is not shown again anyway.
func (m Mailbox) Sweep() {
	if ns, err := m.notes(); err == nil {
		_ = MarkDelivered(m.shownBy(ns, true))
	}
}

func (m Mailbox) shownBy(ns []Note, shown bool) []Note {
	top := m.seen()
	return slices.DeleteFunc(slices.Clone(ns), func(n Note) bool {
		v, _ := n.number()
		return (v <= top) != shown
	})
}

// Pending lists the notes not yet shown, oldest first.
func (m Mailbox) Pending() ([]Note, error) {
	ns, err := m.notes()
	return m.shownBy(ns, false), err
}

// notes lists the notes in the mailbox, shown or not.
func (m Mailbox) notes() ([]Note, error) {
	dir := filepath.Join(string(m), MailboxDir)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Note
	for _, ent := range ents { // sorted by name; the names are numbers of one width
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), noteExt) {
			continue
		}
		path := filepath.Join(dir, ent.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		n := Note{path: path, from: "?", text: strings.TrimSpace(string(b))}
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

// MarkDelivered moves the notes to delivered/, so they are shown once.
func MarkDelivered(ns []Note) error {
	for _, n := range ns {
		if err := os.Rename(n.path, filepath.Join(filepath.Dir(n.path), DeliveredDir, filepath.Base(n.path))); err != nil {
			return err
		}
	}
	return nil
}

// Section renders the notes under the words that introduce them; "" for none.
func Section(intro string, ns []Note) string {
	if len(ns) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Mailbox\n\n" + intro + "\n")
	for i, n := range ns {
		fmt.Fprintf(&b, "\n### Note %d, from %s, %s\n\n%s\n", i+1, n.from, n.at, n.text)
	}
	return b.String()
}

package wincap

import (
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The generic role text of every window; role.md of a window adds what is
// specific to it.
//
//go:embed role.md
var genericRole string

// Role is what the standing text of one window is made of. Private is the
// directory of the project's private documents, "" for the development window.
type Role struct {
	ID, Project, Cwd, Foreman, Inbox string
	State, Archive, Private          string
	OwnFile                          string
}

// Prompt is the standing text of a window: the generic rules with its ability
// list and its own role.md, and nothing that changes by itself while it runs.
func (s Set) Prompt(r Role) (string, error) {
	own, err := os.ReadFile(r.OwnFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	kind, private := "development", ""
	if r.Private != "" { // D-686
		kind = "requirement"
		private = "\n" + r.Private + " holds this project's private documents (old design notes,\n" +
			"personal notes). Never copy them into the repository, a commit, a draft's text or a pull request.\n"
	}
	text := strings.NewReplacer(
		"{private}", private, "{id}", r.ID, "{kind}", kind, "{project}", r.Project, "{cwd}", r.Cwd,
		"{state}", r.State, "{archive}", r.Archive, "{abilities}", s.ShortList(), "{foreman}", r.Foreman, "{inbox}", r.Inbox,
	).Replace(genericRole)
	if o := strings.TrimSpace(string(own)); o != "" {
		text += "\n## This project\n\n" + o + "\n"
	}
	return text, nil
}

// CurrentForeman is the path a window is to run foreman by (D-726): a binary of
// one release gives way to the `current` link, so that the hooks of a running
// window run what is deployed now. Releases are under the home, which a
// requirement window may read.
func CurrentForeman(home, bin string) string {
	service := filepath.Join(home, "services", "foreman")
	current := filepath.Join(service, "current", "bin", "foreman")
	real, err := filepath.EvalSymlinks(bin)
	releases, rerr := filepath.EvalSymlinks(filepath.Join(service, "releases"))
	if err != nil || rerr != nil || !strings.HasPrefix(real, releases+string(filepath.Separator)) {
		return bin
	}
	if _, err := os.Stat(current); err != nil {
		return bin
	}
	return current
}

// OpenNotes is what main is shown at every start, fresh or -c: the notes other
// windows left while it was closed (D-378). An unreadable list does not stop
// the window; main is told to look itself.
func OpenNotes(notes func() (string, error), foreman string) string {
	list, err := notes()
	switch {
	case err != nil:
		return "\n## Open notes\n\nThe open notes could not be read (" + err.Error() + "). " +
			"Run `" + foreman + " note list` yourself before anything else.\n"
	case strings.TrimSpace(list) == "":
		return ""
	}
	return "\n## Open notes\n\nOther windows left these notes while you were closed. Handle them first, then run `" +
		foreman + " note done <id>` for each one finished.\n\n" + list + "\n"
}

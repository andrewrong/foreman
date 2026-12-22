package procid

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// startSlack covers the coarse process start time some systems report.
const startSlack = 2 * time.Second

// Stale is a live process whose program file changed or vanished after it
// started: the process still runs the old code (D-574).
type Stale struct {
	Pid     int
	Exe     string
	Gone    bool      // the file no longer exists
	ModTime time.Time // the file's mtime when it was replaced; zero when Gone
}

// StaleExecutables lists the calling user's live processes whose executable is
// called name and whose file was deleted, or modified after the process began.
// An error means the process table could not be read.
func StaleExecutables(name string) ([]Stale, error) {
	var out []Stale
	err := walk(func(pid int, exe, short string, started time.Time) {
		if exe == "" {
			if short == name { // the path is unreadable because the file is gone
				out = append(out, Stale{Pid: pid, Gone: true})
			}
			return
		}
		gone := strings.HasSuffix(exe, " (deleted)") // Linux names a deleted file so
		exe = strings.TrimSuffix(exe, " (deleted)")
		if filepath.Base(exe) != name {
			return
		}
		fi, err := os.Stat(exe)
		switch {
		case gone || os.IsNotExist(err):
			out = append(out, Stale{Pid: pid, Exe: exe, Gone: true})
		case err == nil && fi.ModTime().After(started.Add(startSlack)):
			out = append(out, Stale{Pid: pid, Exe: exe, ModTime: fi.ModTime()})
		}
	})
	return out, err
}

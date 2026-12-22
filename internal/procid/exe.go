package procid

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// Proc is a live process and the resolved path of the file it executes.
type Proc struct {
	Pid int
	Exe string
}

// Executables lists the live processes of the calling user with the real path
// of their executable (symlinks resolved), the one fact that does not depend
// on how the process was started: argv may be relative or go through a
// current link (D-548). A process whose executable cannot be read (it ended
// meanwhile, or is not ours) is left out; an error means the process table
// itself could not be read.
func Executables() ([]Proc, error) {
	var out []Proc
	err := walk(func(pid int, exe, _ string, _ time.Time) {
		if exe == "" {
			return
		}
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		out = append(out, Proc{Pid: pid, Exe: exe})
	})
	return out, err
}

// walk calls fn for each live process of the calling user whose executable
// path can be read, with its start time. A process whose path cannot be read
// (macOS gives none once the file is deleted) is passed with an empty exe and
// its short name.
func walk(fn func(pid int, exe, name string, started time.Time)) error {
	ps, err := process.ProcessesWithContext(context.Background())
	if err != nil {
		return err
	}
	me := uint32(os.Getuid())
	for _, p := range ps {
		if uids, err := p.Uids(); err == nil && len(uids) > 0 && uids[0] != me {
			continue
		}
		exe, err := p.Exe()
		name := ""
		if err != nil || exe == "" {
			exe = ""
			if name, err = p.Name(); err != nil || name == "" {
				continue
			}
		}
		var started time.Time
		if ms, err := p.CreateTime(); err == nil {
			started = time.UnixMilli(ms)
		}
		fn(int(p.Pid), exe, name, started)
	}
	return nil
}

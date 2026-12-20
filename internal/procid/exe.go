package procid

import (
	"context"
	"os"
	"path/filepath"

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
	ps, err := process.ProcessesWithContext(context.Background())
	if err != nil {
		return nil, err
	}
	me := uint32(os.Getuid())
	var out []Proc
	for _, p := range ps {
		if uids, err := p.Uids(); err == nil && len(uids) > 0 && uids[0] != me {
			continue
		}
		exe, err := p.Exe()
		if err != nil || exe == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		out = append(out, Proc{Pid: int(p.Pid), Exe: exe})
	}
	return out, nil
}

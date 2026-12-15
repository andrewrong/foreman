//go:build darwin || linux

package reap

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// RealSem is the kernel's SysV semaphore table. x/sys/unix has no semctl, so the
// sets come from /proc/sysvipc/sem where it exists and from `ipcs -s -a` on
// macOS, and go away with ipcrm(1), as the shared memory listing does for ipcs.
func RealSem() SemTable { return realSem{} }

type realSem struct{}

func (realSem) List() ([]SemSet, error) {
	if b, err := os.ReadFile("/proc/sysvipc/sem"); err == nil {
		return parseProcSem(string(b), os.Getuid()), nil
	}
	out, err := SysOutput("ipcs", "-s", "-a")
	if err != nil {
		return nil, err
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return parseIpcsSem(string(out), name), nil
}

func (realSem) PgRunning() (bool, error) {
	out, err := SysOutput("ps", "-U", strconv.Itoa(os.Getuid()), "-o", "comm=")
	if err != nil {
		return true, err // cannot tell: treat as running
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(filepath.Base(strings.TrimSpace(line)), "postgres") {
			return true, nil
		}
	}
	return false, nil
}

func (realSem) Remove(id int) error {
	_, err := SysOutput("ipcrm", "-s", strconv.Itoa(id))
	return err
}

// parseProcSem reads /proc/sysvipc/sem: key semid perms nsems uid ...
func parseProcSem(s string, uid int) []SemSet {
	var out []SemSet
	for _, line := range strings.Split(s, "\n") {
		fs := strings.Fields(line)
		if len(fs) < 5 {
			continue
		}
		id, e1 := strconv.Atoi(fs[1])
		n, e2 := strconv.Atoi(fs[3])
		u, e3 := strconv.Atoi(fs[4])
		if e1 == nil && e2 == nil && e3 == nil && u == uid {
			out = append(out, SemSet{ID: id, Nsems: n})
		}
	}
	return out
}

// parseIpcsSem reads macOS `ipcs -s -a` rows:
// "s ID KEY MODE OWNER GROUP CREATOR CGROUP NSEMS OTIME CTIME".
func parseIpcsSem(s, owner string) []SemSet {
	var out []SemSet
	for _, line := range strings.Split(s, "\n") {
		fs := strings.Fields(line)
		if len(fs) < 9 || fs[0] != "s" || fs[4] != owner {
			continue
		}
		id, e1 := strconv.Atoi(fs[1])
		n, e2 := strconv.Atoi(fs[8])
		if e1 == nil && e2 == nil {
			out = append(out, SemSet{ID: id, Nsems: n})
		}
	}
	return out
}

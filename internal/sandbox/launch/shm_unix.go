//go:build darwin || linux

package launch

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// RealShm is the kernel's SysV shared memory table. Segment ids come from
// /proc/sysvipc/shm where it exists and from `ipcs -m` on macOS (the kernel
// offers no listing call there, and x/sys has none); each segment is then
// examined and removed with shmctl(2) through golang.org/x/sys/unix.
func RealShm() ShmTable { return realShm{} }

type realShm struct{}

func (realShm) List() ([]ShmSeg, error) {
	ids, err := shmIDs()
	if err != nil {
		return nil, err
	}
	uid := uint32(os.Getuid())
	var out []ShmSeg
	for _, id := range ids {
		var d unix.SysvShmDesc
		if _, err := unix.SysvShmCtl(id, unix.IPC_STAT, &d); err != nil || d.Perm.Uid != uid {
			continue // gone meanwhile, or not ours
		}
		cpid := int(d.Cpid)
		out = append(out, ShmSeg{ID: id, Nattch: int(d.Nattch), Cpid: cpid, Size: int(d.Segsz), CreatorAlive: pidAlive(cpid)})
	}
	return out, nil
}

func (realShm) Remove(id int) error {
	_, err := unix.SysvShmCtl(id, unix.IPC_RMID, nil)
	return err
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func shmIDs() ([]int, error) {
	if f, err := os.Open("/proc/sysvipc/shm"); err == nil {
		defer f.Close()
		var ids []int
		sc := bufio.NewScanner(f)
		for sc.Scan() { // key shmid perms ...
			if fs := strings.Fields(sc.Text()); len(fs) > 1 {
				if id, err := strconv.Atoi(fs[1]); err == nil {
					ids = append(ids, id)
				}
			}
		}
		return ids, sc.Err()
	}
	cmd := exec.Command(ipcsPath(), "-m")
	cmd.Env = []string{"LC_ALL=C", "PATH=/bin:/usr/bin"}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, line := range strings.Split(string(out), "\n") { // "m <id> <key> ..."
		if fs := strings.Fields(line); len(fs) > 2 && fs[0] == "m" {
			if id, err := strconv.Atoi(fs[1]); err == nil {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

func ipcsPath() string {
	for _, p := range []string{"/usr/bin/ipcs", "/bin/ipcs"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "ipcs"
}

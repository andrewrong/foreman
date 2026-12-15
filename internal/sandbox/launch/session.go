package launch

import (
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/andrewrong/foreman/internal/procid"
)

// sessionMembers lists the processes of this user whose session id is sid,
// except the caller (D-442). A session leader made by setsid (StartDetached,
// ExecRunner) gives every descendant its session id; a descendant keeps it
// through double forks, new process groups (an agent CLI's job control) and a
// changed TMPDIR or environment, and only a setsid of its own leaves it. No
// environment is read, so it also finds Apple platform binaries (`yes`,
// `sleep`), whose environment `ps -E` cannot show. The id outlives the leader:
// it names the session until the last member is gone.
func sessionMembers(sid int) ([]int, error) {
	if sid <= 1 || sid == os.Getpid() {
		return nil, nil
	}
	if mine, err := unix.Getsid(0); err == nil && mine == sid {
		return nil, nil // never the caller's own session
	}
	out, err := sysOutput("ps", "-A", "-o", "pid=")
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(f)
		if err != nil || pid <= 1 || pid == self {
			continue
		}
		if got, err := unix.Getsid(pid); err == nil && got == sid {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// sessionOf names the session of the Run in runDir: the pid in its pid.json,
// when that file can be trusted. It cannot when the process of that pid exists
// but started at another time than recorded: the pid was recycled, and the
// session id would name somebody else's processes. A pid that no longer exists
// is trusted, because the kernel does not reuse a pid while it is a session id
// in use.
func sessionOf(runDir string) (sid int, ok bool) {
	pf, found, err := ReadPidFile(runDir)
	if err != nil || !found || !usableDir(runDir) {
		return 0, false
	}
	return pf.Pid, sessionTrusted(pf.Pid, pf.StartTime)
}

// sessionTrusted reports whether pid, recorded with the start time start, can
// still name its session: no live process of that pid started at another time.
func sessionTrusted(pid int, start string) bool {
	now, _, exists := ProcInfo(pid)
	return !exists || procid.Same("", pid, now, start)
}

// killSession sends SIGKILL to every member of session sid and returns the pids
// reached. It does not go through signalAll's test guard: members of a session
// foreman made are its own processes, and sessionMembers refuses the caller's
// session.
func killSession(kill func(int, syscall.Signal) error, sid int) ([]int, error) {
	pids, err := sessionMembers(sid)
	var reached []int
	for _, pid := range pids {
		if kill(pid, syscall.SIGKILL) == nil {
			reached = append(reached, pid)
		}
	}
	return reached, err
}

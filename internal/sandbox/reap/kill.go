package reap

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// KillRun terminates a Run's session (kill_run, ACR-28): first the process
// group recorded in pid.json (the launcher called setsid, so pgid == pid), then
// every process of that session id, which catches double-forked orphans and
// children in a new process group (D-442), then every leftover process whose
// TMPDIR points into the run directory or shortTmp, the Run's short TMPDIR (D-102), which
// catches children that escaped the session with their own setsid. It returns
// the pids it signalled; finding none means the Run is already gone.
func KillRun(runDir, shortTmp string) ([]int, error) { return killRun(syscall.Kill, runDir, shortTmp) }

func killRun(kill func(int, syscall.Signal) error, runDir, shortTmp string) ([]int, error) {
	var killed []int
	if pf, ok, err := ReadPidFile(runDir); err != nil {
		return nil, err
	} else if ok && usableDir(runDir) && pf.Alive() { // never the working directory's
		killed = signalAll(kill, []int{pf.Pid}, syscall.SIGKILL)
	}
	// D-442: everything that still has the session's id, wherever it forked to.
	if sid, ok := sessionOf(runDir); ok {
		members, err := killSession(kill, sid)
		killed = append(killed, members...)
		if err != nil {
			return killed, err
		}
	}
	left, err := ScanTmpdir(runDir, shortTmp)
	if err != nil {
		return killed, err
	}
	return append(killed, signalAll(kill, left, syscall.SIGKILL)...), nil
}

// ScanTmpdir lists the processes of this user whose environment sets TMPDIR to
// runDir or a path below it, or to shortTmp, the Run's short TMPDIR under
// launch.ShortTmpRoot (fm-<run id>-<tag>; empty for none). It reads /proc/<pid>/environ where /proc exists
// and `ps -E` (environment appended to the command line) elsewhere. `ps -E`
// shows only the caller's own processes, which is all a session can be. The
// scanning process itself is excluded. The match is a whole TMPDIR=<path>
// word, so a sibling run directory sharing a prefix is not hit. Limits: a
// process that changed its own TMPDIR is not found, and on macOS a command
// line argument spelled TMPDIR=<run dir> would be a false positive.
func ScanTmpdir(runDir, shortTmp string) ([]int, error) {
	m := tmpMatcher{runDir: runDir}
	if usableDir(runDir) {
		m.short = shortTmp
	}
	return scanTmp(m)
}

func scanTmp(m tmpMatcher) ([]int, error) {
	self := os.Getpid()
	var pids []int
	if ents, err := os.ReadDir("/proc"); err == nil {
		for _, e := range ents {
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid == self {
				continue
			}
			env, err := os.ReadFile("/proc/" + e.Name() + "/environ")
			if err != nil {
				continue
			}
			if slices.ContainsFunc(strings.Split(string(env), "\x00"), m.match) {
				pids = append(pids, pid)
			}
		}
		return pids, nil
	}
	out, err := SysOutput("ps", "-axE", "-ww", "-o", "pid=,command=")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		pidStr, rest, ok := strings.Cut(strings.TrimSpace(line), " ")
		pid, perr := strconv.Atoi(pidStr)
		if !ok || perr != nil || pid == self {
			continue
		}
		if slices.ContainsFunc(strings.Fields(rest), m.match) {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// tmpMatcher recognises a TMPDIR=<path> word that belongs to a Run: the run
// directory or the Run's short TMPDIR (short is empty when it cannot be named).
type tmpMatcher struct{ runDir, short string }

func (m tmpMatcher) match(kv string) bool {
	v, ok := strings.CutPrefix(kv, "TMPDIR=")
	return ok && (inside(v, m.runDir) || inside(v, m.short))
}

func inside(v, dir string) bool { return usableDir(dir) && (v == dir || strings.HasPrefix(v, dir+"/")) }

// usableDir reports whether dir can name a Run's processes: an empty, relative
// or root path would name everybody's (D-356).
func usableDir(dir string) bool { return filepath.IsAbs(dir) && filepath.Clean(dir) != "/" }

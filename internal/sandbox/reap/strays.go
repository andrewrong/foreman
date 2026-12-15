package reap

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// strayPoll is how often ReapStrays looks whether the terminated are gone.
const strayPoll = 100 * time.Millisecond

// ReapStrays ends the processes of this user that belong to a command and are
// still running: those whose TMPDIR lies in one of dirs and every member of the
// sessions sids (the session ids of commands started with setsid, D-442, which
// find what forked into another group or changed its TMPDIR). SIGTERM to each
// (and the TMPDIR ones' own group), then, for those alive when grace has passed
// on clk, SIGKILL (D-325). Postgres started by pg_ctl calls setsid and so is
// out of the command's process group, but it keeps the run's TMPDIR; SIGTERM
// lets it free its shared memory. It returns how many processes it found.
func ReapStrays(clk clock.Clock, grace time.Duration, sids []int, dirs ...string) (int, error) {
	return reapStrays(syscall.Kill, clk, grace, sids, dirs...)
}

func reapStrays(kill func(int, syscall.Signal) error, clk clock.Clock, grace time.Duration, sids []int, dirs ...string) (int, error) {
	var found, members []int
	for _, d := range dirs {
		pids, err := scanTmp(tmpMatcher{runDir: d})
		if err != nil {
			return 0, err
		}
		found = append(found, pids...)
	}
	for _, sid := range sids {
		pids, err := sessionMembers(sid)
		if err != nil {
			return 0, err
		}
		members = append(members, pids...)
	}
	all := slices.Compact(slices.Sorted(slices.Values(slices.Concat(found, members))))
	if len(all) == 0 {
		return 0, nil
	}
	send := func(sig syscall.Signal, only []int) {
		signalAll(kill, only, sig)
		for _, pid := range members {
			if slices.Contains(only, pid) && !slices.Contains(found, pid) {
				_ = kill(pid, sig) // a session's own: no test guard (see killSession)
			}
		}
	}
	send(syscall.SIGTERM, all)
	deadline := clk.NewTimer(grace)
	defer deadline.Stop()
	for len(alive(all)) > 0 {
		select {
		case <-deadline.C():
			send(syscall.SIGKILL, alive(all))
			return len(all), nil
		case <-clk.After(strayPoll):
		}
	}
	return len(all), nil
}

// signalAll signals each pid and its own group and returns the pids reached.
// Pid 1 is never a target (-1 means everything); targets decides the rest.
func signalAll(kill func(int, syscall.Signal) error, pids []int, sig syscall.Signal) (reached []int) {
	may := targets(testing.Testing(), os.Getpid(), psRow)
	for _, pid := range pids {
		if pid <= 1 || !may(pid) {
			continue
		}
		group := kill(-pid, sig) // its own group, if it leads one
		if self := kill(pid, sig); self == nil || group == nil {
			reached = append(reached, pid)
		}
	}
	return reached
}

// targets is the one place that decides whom signalAll may reach. A test binary
// of any package gets the guard without asking: on 2026-12-09 a test signalled
// the owner's whole session, the live daemon included (D-356). It reaches only
// its own children and processes born in a later second than itself.
func targets(inTest bool, self int, row func(int, string) []string) func(int) bool {
	if !inTest {
		return func(int) bool { return true }
	}
	read := func(pid int) (parent string, born time.Time) { // ps lstart: whole seconds
		if f := row(pid, "ppid=,lstart="); len(f) > 1 {
			parent = f[0]
			born, _ = time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(f[1:], " "))
		}
		return parent, born
	}
	_, mine := read(self)
	return func(pid int) bool {
		parent, born := read(pid)
		return parent == strconv.Itoa(self) || !mine.IsZero() && born.After(mine)
	}
}

func alive(pids []int) []int {
	return slices.DeleteFunc(slices.Clone(pids), func(pid int) bool {
		if !PidAlive(pid) {
			return true
		}
		_, zombie, _ := ProcInfo(pid) // a zombie is dead: only its parent's wait removes it
		return zombie
	})
}

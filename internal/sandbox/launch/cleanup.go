package launch

import (
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/sandbox/reap"
)

// Cleanup is the end-of-command sweep of one L0 command (D-325).
type Cleanup struct {
	l        Launcher
	tmp      string
	base     []ShmSeg // the listing before the command
	baseErr  error
	orphans  []int // removed before the command (D-355)
	orphErr  error
	semGone  []int // semaphore sets removed before the command (D-447)
	semErr   error
	sessions []sessionRef // the commands' leaders: their session ids (D-442)
}

type sessionRef struct {
	pid   int
	start string
}

// track records a started command's leader. Its start time is read now, so End
// can tell the session from a later process that got the same pid.
func (c *Cleanup) track(pid int) {
	start, _, _ := ProcInfo(pid)
	c.sessions = append(c.sessions, sessionRef{pid, start})
}

// BeginCleanup records the SysV shared memory segments that exist before a
// command runs, so End removes only what the command leaves behind, and removes
// the orphans among them that an earlier run or a crash left (D-355).
func (l Launcher) BeginCleanup(pol policy.Policy) *Cleanup {
	c := &Cleanup{l: l, tmp: pol.Tmp()}
	t := l.shm()
	c.base, c.baseErr = t.List()
	// However old: what a killed postmaster of an earlier run left.
	c.orphans, c.orphErr = removeShm(t, c.base, func(s ShmSeg) bool { return s.Size == pgShmSize })
	c.semGone, c.semErr = reap.SweepSem(l.sem())
	return c
}

func (l Launcher) sem() reap.SemTable {
	if l.Sem != nil {
		return l.Sem
	}
	return reap.RealSem()
}

func (l Launcher) shm() ShmTable {
	if l.Shm != nil {
		return l.Shm
	}
	return RealShm()
}

func (l Launcher) clk() clock.Clock {
	if l.Clock != nil {
		return l.Clock
	}
	return clock.Real()
}

// End runs when the command is over, whatever its outcome (including a kill at
// the time limit): it terminates stray processes still carrying the run's
// TMPDIR, then removes the shared memory segments created since BeginCleanup
// with nobody attached. It returns one log line, "" when there was nothing to
// clean.
func (c *Cleanup) End() string {
	grace := c.l.KillGrace
	if grace <= 0 {
		grace = DefaultKillGrace
	}
	var sids []int
	for _, r := range c.sessions {
		if reap.SessionTrusted(r.pid, r.start) {
			sids = append(sids, r.pid)
		}
	}
	strays, serr := reap.ReapStrays(c.l.clk(), grace, sids, c.tmp)
	var removed []int
	var rerr error
	if c.baseErr == nil {
		removed, rerr = SweepShm(c.l.shm(), c.base)
	}
	semNow, semNowErr := reap.SweepSem(c.l.sem())
	var parts []string
	if len(c.orphans) > 0 {
		parts = append(parts, fmt.Sprintf("removed %d orphan SysV shared memory segment(s) %v", len(c.orphans), c.orphans))
	}
	if strays > 0 {
		parts = append(parts, fmt.Sprintf("terminated %d stray process(es) of the command", strays))
	}
	if len(removed) > 0 {
		parts = append(parts, fmt.Sprintf("removed %d leftover SysV shared memory segment(s) %v", len(removed), removed))
	}
	if gone := append(slices.Clone(c.semGone), semNow...); len(gone) > 0 {
		parts = append(parts, fmt.Sprintf("removed %d orphan SysV semaphore set(s) %v", len(gone), gone))
	}
	for _, err := range []error{c.orphErr, c.semErr, serr, rerr, semNowErr} {
		if err != nil {
			parts = append(parts, "cleanup error: "+err.Error())
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "# cleanup: " + strings.Join(parts, "; ")
}

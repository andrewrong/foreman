package launch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/reap"
)

// Limits keeps a session tree from pinning the host (D-443). The zero value
// sets nothing.
//
// Enforcement by platform: Nice and the CPU watchdog work on macOS and Linux.
// RLIMIT_NPROC is deliberately not set: it counts per user, not per session,
// so on macOS (and for a shared uid on Linux) it would cap foreman's own
// processes and every other process of the owner.
type Limits struct {
	// Nice is the priority penalty (1..19) of the whole session tree, set by
	// the launcher before exec so every descendant inherits it; the agent cannot
	// do it itself inside the sandbox. 0 leaves the priority alone.
	Nice int
	// CPUPercent and CPUAfter drive the watchdog: a descendant that is not an
	// agent CLI or a build/test runner and stays at or above CPUPercent for
	// longer than CPUAfter is killed. Either zero switches it off.
	CPUPercent int
	CPUAfter   time.Duration
}

// envNice carries Limits.Nice to the launcher process; runSession reads and
// removes it before exec, so the session never sees it.
const envNice = "FOREMAN_SESSION_NICE"

// WatchLog is the file in the run directory that records what the CPU
// watchdog killed.
const WatchLog = "cpu-watchdog.log"

// applyNice lowers the priority of the calling process (the launcher, about
// to exec the session) as requested by envNice. A process that is already nicer
// than that keeps its priority: the value is a penalty, and raising priority
// again is denied to an unprivileged process (a zsh background job starts at 5,
// foreman cpu adds 10).
func applyNice() error {
	v, ok := os.LookupEnv(envNice)
	if !ok {
		return nil
	}
	_ = os.Unsetenv(envNice)
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return nil
	}
	err = syscall.Setpriority(syscall.PRIO_PROCESS, 0, n)
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return nil // only refused when it would raise our priority
	}
	return err
}

// startWatch runs the CPU watchdog of the session led by pid until stop is
// closed, or with a nil stop until the session is gone; its kills are appended
// to WatchLog in runDir.
func (l Limits) startWatch(clk clock.Clock, runDir string, pid int, stop <-chan struct{}) {
	if l.CPUPercent <= 0 || l.CPUAfter <= 0 {
		return
	}
	if clk == nil {
		clk = clock.Real()
	}
	w := reap.Watch{Clock: clk, SID: pid, UntilGone: stop == nil, Percent: float64(l.CPUPercent), After: l.CPUAfter,
		Note: func(s string) {
			f, err := os.OpenFile(filepath.Join(runDir, WatchLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return
			}
			defer f.Close()
			fmt.Fprintf(f, "%s %s\n", clk.Now().UTC().Format(time.RFC3339), s)
		}}
	go w.Run(stop)
}

// Rewatch puts the CPU watchdog back on a session that an earlier daemon
// started (D-680).
func (l Limits) Rewatch(clk clock.Clock, runDir string, pid int) {
	l.startWatch(clk, runDir, pid, nil)
}

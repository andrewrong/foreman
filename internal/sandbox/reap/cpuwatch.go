package reap

import (
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Proc is one process of a session as the CPU watchdog sees it.
type Proc struct {
	Pid  int
	CPU  float64 // percent of one core, as ps reports it
	Comm string
}

// exempt reports the agent CLIs and the build/test runners that may use a
// core for long: the watchdog never kills them (D-443). Matching is on the
// base name of the command; Go test binaries end in ".test".
func exempt(comm string) bool {
	b := filepath.Base(comm)
	if strings.HasSuffix(b, ".test") {
		return true
	}
	switch b {
	case "claude", "codex", "gemini", "opencode",
		"go", "gofmt", "compile", "link", "asm", "cgo", "vet",
		"cc1", "cc1plus", "clang", "gcc", "ld", "make",
		"cargo", "rustc", "node", "npm", "tsc", "java",
		"pytest", "mvn", "gradle":
		return true
	}
	return false
}

// Watch is the CPU backstop of a session (D-443): a descendant that is not
// exempt and stays at or above Percent for longer than After is killed. The
// count is continuous: one reading below the threshold restarts it.
type Watch struct {
	Clock    clock.Clock
	SID      int
	Percent  float64
	After    time.Duration
	Interval time.Duration // between samples; 0 means 30s
	// Sample lists the session's processes; nil means sampleSession(SID).
	Sample func() ([]Proc, error)
	// Kill ends a process; nil means SIGKILL.
	Kill func(pid int)
	// Note receives one line per kill (the trace of what happened).
	Note func(string)
	// UntilGone ends Run by itself once the session has no process left, for a
	// session this daemon did not start and so cannot wait for (D-680).
	UntilGone bool
}

// Run samples until stop is closed.
func (w Watch) Run(stop <-chan struct{}) {
	iv := w.Interval
	if iv <= 0 {
		iv = 30 * time.Second
	}
	sample := w.Sample
	if sample == nil {
		sample = func() ([]Proc, error) { return sampleSession(w.SID) }
	}
	kill := w.Kill
	if kill == nil {
		kill = func(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }
	}
	since := map[int]time.Time{} // pid -> first reading of the current hot streak
	for {
		select {
		case <-stop:
			return
		case <-w.Clock.After(iv):
		}
		procs, err := sample()
		if err != nil {
			continue
		}
		if w.UntilGone && len(procs) == 0 {
			return
		}
		now := w.Clock.Now()
		seen := map[int]bool{}
		for _, p := range procs {
			if exempt(p.Comm) || p.CPU < w.Percent {
				continue
			}
			seen[p.Pid] = true
			first, ok := since[p.Pid]
			if !ok {
				since[p.Pid] = now
				continue
			}
			if now.Sub(first) > w.After {
				kill(p.Pid)
				delete(since, p.Pid)
				if w.Note != nil {
					w.Note(fmt.Sprintf("cpu watchdog: killed pid %d (%s) at >=%.0f%% CPU for over %s", p.Pid, filepath.Base(p.Comm), w.Percent, w.After))
				}
			}
		}
		maps.DeleteFunc(since, func(pid int, _ time.Time) bool { return !seen[pid] })
	}
}

// sampleSession lists the members of session sid with their CPU and command.
func sampleSession(sid int) ([]Proc, error) {
	pids, err := sessionMembers(sid)
	if err != nil || len(pids) == 0 {
		return nil, err
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	out, err := SysOutput("ps", "-o", "pid=,pcpu=,comm=", "-p", strings.Join(list, ","))
	if err != nil && len(out) == 0 {
		return nil, err // ps exits 1 when some of the pids are already gone
	}
	var procs []Proc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		cpu, e2 := strconv.ParseFloat(f[1], 64)
		if e1 != nil || e2 != nil {
			continue
		}
		procs = append(procs, Proc{Pid: pid, CPU: cpu, Comm: strings.Join(f[2:], " ")})
	}
	return procs, nil
}

// Package procid tells which process a pid names: its start time as ps
// reports it, in a form that does not depend on the caller's TZ or locale
// (D-418). Shared by the keeper's service records and the sandbox's session
// records.
package procid

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// lstartLayout is how ps prints a start time (LC_ALL=C), in the zone of its TZ.
const lstartLayout = "Mon Jan _2 15:04:05 2006"

// Info reports the start time and zombie state of pid; ok is false when ps
// told nothing: no such process, or ps could not be run. ps is the binary to
// run, empty for the system one. The start is RFC3339 in UTC.
func Info(ps string, pid int) (start string, zombie, ok bool) {
	raw, zombie, ok := psStart(ps, pid, "TZ=UTC")
	if !ok {
		return "", false, false
	}
	t, err := time.ParseInLocation(lstartLayout, raw, time.UTC)
	if err != nil {
		return raw, zombie, true
	}
	return t.Format(time.RFC3339), zombie, true
}

// psStart is ps's own start-time text for pid. tz is the TZ entry ps runs
// with; empty means no TZ at all, so ps uses the system zone.
func psStart(ps string, pid int, tz string) (start string, zombie, ok bool) {
	if ps == "" {
		ps = "/bin/ps"
		if _, err := os.Stat(ps); err != nil {
			ps = "/usr/bin/ps"
		}
	}
	cmd := exec.Command(ps, "-o", "lstart=,stat=", "-p", strconv.Itoa(pid))
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TZ=") && !strings.HasPrefix(e, "LC_ALL=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	if tz != "" {
		cmd.Env = append(cmd.Env, tz)
	}
	out, err := cmd.Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 {
		return "", false, false
	}
	return strings.Join(f[:len(f)-1], " "), strings.HasPrefix(f[len(f)-1], "Z"), true
}

// Same reports whether recorded names the start time that Info reported as
// start. A record from before D-418 is ps text in the zone its writer ran in,
// which is the system zone or UTC; both are tried, whatever TZ the caller has.
func Same(ps string, pid int, start, recorded string) bool {
	if start == recorded {
		return true
	}
	if recorded == "" {
		return false
	}
	if _, err := time.Parse(time.RFC3339, recorded); err == nil {
		return false
	}
	if t, err := time.ParseInLocation(lstartLayout, recorded, time.UTC); err == nil && t.Format(time.RFC3339) == start {
		return true // the writer ran with TZ=UTC
	}
	local, _, ok := psStart(ps, pid, "")
	return ok && local == recorded
}

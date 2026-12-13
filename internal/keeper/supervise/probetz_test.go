package supervise

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// helperChild starts a real child process that blocks until the test ends.
func helperChild(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "SUPERVISE_HELPER=block")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

// legacyStart is what an older keeper wrote: ps lstart in the system zone
// (tz empty) or in the zone tz.
func legacyStart(t *testing.T, pid int, tz string) string {
	t.Helper()
	cmd := exec.Command("/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	env := []string{}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TZ=") {
			env = append(env, e)
		}
	}
	if tz != "" {
		env = append(env, "TZ="+tz)
	}
	cmd.Env = append(env, "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

func TestProbeLegacyStartIgnoresCallerTz(t *testing.T) {
	pid := helperChild(t)
	legacy := legacyStart(t, pid, "") // as the keeper wrote it, system zone
	for _, tz := range []string{"Pacific/Auckland", "UTC"} {
		t.Setenv("TZ", tz)
		if got := (PidFile{Pid: pid, StartTime: legacy}).Probe(); got != Live {
			t.Fatalf("legacy pid.json under TZ=%s: %v, want Live", tz, got)
		}
	}
}

func TestProbeNewStartIsZoneFree(t *testing.T) {
	pid := helperChild(t)
	start, _, ok := ProcInfo(pid)
	if !ok {
		t.Fatal("no process")
	}
	if _, err := time.Parse(time.RFC3339, start); err != nil || !strings.HasSuffix(start, "Z") {
		t.Fatalf("start %q is not RFC3339 UTC", start)
	}
	for _, tz := range []string{"UTC", "Pacific/Auckland", "America/Los_Angeles"} {
		t.Setenv("TZ", tz)
		if got := (PidFile{Pid: pid, StartTime: start}).Probe(); got != Live {
			t.Fatalf("TZ=%s: %v, want Live", tz, got)
		}
	}
}

func TestProbeStartMismatchIsDead(t *testing.T) {
	pid := helperChild(t)
	start, _, _ := ProcInfo(pid)
	tm, err := time.Parse(time.RFC3339, start)
	if err != nil {
		t.Fatal(err)
	}
	other := tm.Add(-time.Hour)
	t.Setenv("TZ", "Pacific/Auckland")
	for _, rec := range []string{
		other.UTC().Format(time.RFC3339),
		other.Local().Format("Mon Jan _2 15:04:05 2006"), // legacy form, wrong time
	} {
		if got := (PidFile{Pid: pid, StartTime: rec}).Probe(); got != Dead {
			t.Fatalf("record %q: %v, want Dead", rec, got)
		}
	}
}

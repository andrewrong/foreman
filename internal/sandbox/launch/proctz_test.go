package launch

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// legacySessionStart is what an older launcher wrote: ps lstart in the system zone.
func legacySessionStart(t *testing.T, pid int) string {
	t.Helper()
	cmd := exec.Command("/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TZ=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

func TestSessionAliveLegacyStartIgnoresCallerTz(t *testing.T) {
	pid := os.Getpid()
	legacy := legacySessionStart(t, pid)
	for _, tz := range []string{"Pacific/Auckland", "UTC"} {
		t.Setenv("TZ", tz)
		if !(PidFile{Pid: pid, StartTime: legacy}).Alive() {
			t.Fatalf("legacy pid.json under TZ=%s is not alive", tz)
		}
	}
}

func TestSessionAliveNewStartIsZoneFree(t *testing.T) {
	start, _, ok := ProcInfo(os.Getpid())
	if !ok {
		t.Skip("ps cannot read this process")
	}
	if _, err := time.Parse(time.RFC3339, start); err != nil {
		t.Fatalf("start %q is not RFC3339", start)
	}
	t.Setenv("TZ", "Pacific/Auckland")
	if !(PidFile{Pid: os.Getpid(), StartTime: start}).Alive() {
		t.Fatal("new-form pid.json is not alive under another TZ")
	}
}

func TestSessionAliveStartMismatchIsDead(t *testing.T) {
	start, _, _ := ProcInfo(os.Getpid())
	tm, err := time.Parse(time.RFC3339, start)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "Pacific/Auckland")
	other := tm.Add(-time.Hour)
	for _, rec := range []string{other.UTC().Format(time.RFC3339), other.Local().Format("Mon Jan _2 15:04:05 2006")} {
		if (PidFile{Pid: os.Getpid(), StartTime: rec}).Alive() {
			t.Fatalf("record %q counted as alive", rec)
		}
	}
}

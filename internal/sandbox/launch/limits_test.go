package launch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-443: the session leader and everything it spawns run at the configured
// nice value, set by foreman before exec (the agent cannot raise its own
// priority penalty inside the sandbox).
func TestDetachedSessionTreeRunsNiced(t *testing.T) {
	h, runDir, _ := startDetachedWith(t, []string{"/bin/sh", "-c",
		`/bin/ps -o nice= -p $$; /bin/sh -c '/bin/ps -o nice= -p $$'`}, Limits{Nice: 10})
	<-h.Done()
	out, _ := os.ReadFile(filepath.Join(runDir, "stdout.log"))
	got := strings.Fields(string(out))
	if len(got) != 2 || got[0] != "10" || got[1] != "10" {
		t.Fatalf("nice of leader and child = %q, want 10 and 10", got)
	}
}

// Without a limit the session keeps the priority it was started with.
func TestDetachedSessionWithoutNiceKeepsPriority(t *testing.T) {
	h, runDir, _ := startDetachedWith(t, []string{"/bin/sh", "-c", `/bin/ps -o nice= -p $$`}, Limits{})
	<-h.Done()
	out, _ := os.ReadFile(filepath.Join(runDir, "stdout.log"))
	if got := strings.TrimSpace(string(out)); got != "0" {
		t.Fatalf("nice = %q, want 0", got)
	}
}

package launch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

// Without a limit the session keeps the priority it was started with: the
// test process's own, which is not 0 when the shell that started the tests ran
// them as a background job (zsh BG_NICE starts those at 5).
func TestDetachedSessionWithoutNiceKeepsPriority(t *testing.T) {
	h, runDir, _ := startDetachedWith(t, []string{"/bin/sh", "-c", `/bin/ps -o nice= -p $$`}, Limits{})
	<-h.Done()
	out, _ := os.ReadFile(filepath.Join(runDir, "stdout.log"))
	own, err := exec.Command("/bin/ps", "-o", "nice=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), strings.TrimSpace(string(own)); got != want {
		t.Fatalf("nice = %q, want the test process's own %q", got, want)
	}
}

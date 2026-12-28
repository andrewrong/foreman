package stages

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// niceDump is an adapter whose process writes its own nice value to a file.
type niceDump struct {
	envDump
	out string
}

func (n niceDump) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"/bin/sh", "-c", `/bin/ps -o nice= -p $$ > ` + n.out}, Timeout: time.Minute}, nil
}

// D-443: Session.Limits reaches the launcher, so the model process of a Run
// starts at the configured nice value.
func TestSessionLimitsNiceReachesTheProcess(t *testing.T) {
	t.Parallel()
	s, job, out := envSession(t)
	s.Limits = launch.Limits{Nice: 10}
	s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return niceDump{out: out}, nil }
	// A penalty never raises priority: tests started as a zsh background job
	// under foreman cpu already run above 10.
	want := strconv.Itoa(max(10, niceOf(t)))
	if got := startEnv(t, s, job, out); strings.TrimSpace(got) != want {
		t.Fatalf("session nice = %q, want %s", got, want)
	}
}

// niceOf is the nice value of a process started behind prefix.
func niceOf(t *testing.T, prefix ...string) int {
	t.Helper()
	argv := append(prefix, "/bin/sh", "-c", `/bin/ps -o nice= -p $$`)
	raw, err := exec.Command(argv[0], argv[1:]...).Output()
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// D-443: the nice value is a penalty. A launcher that already runs nicer than
// session_nice keeps its own priority and the session still starts; lowering
// the number would need privileges and used to kill the launch.
func TestSessionNiceAlreadyNicerStillStarts(t *testing.T) {
	t.Parallel()
	s, job, out := envSession(t)
	s.Limits = launch.Limits{Nice: 10}
	s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return niceDump{out: out}, nil }
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.Exe = filepath.Join(job.RunDir, "niced")
	script := "#!/bin/sh\nexec /usr/bin/nice -n 20 '" + self + "' \"$@\"\n"
	if err := os.WriteFile(s.Exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	want := strconv.Itoa(niceOf(t, "/usr/bin/nice", "-n", "20"))
	if got := startEnv(t, s, job, out); strings.TrimSpace(got) != want {
		t.Fatalf("session nice = %q, want the launcher's own %s", got, want)
	}
}

package tools

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// diagnoseBrowser prints, for a real-browser failure, what the host and the
// browser do on their own: the binary and its version, the sysctls behind the
// sandbox choice, and a bare headless start with and without the sandbox, each
// with its argv, elapsed time, exit state and stderr tail. It runs only on
// failure, so a CI log shows where the 20 s went without a rerun.
func diagnoseBrowser(t *testing.T, bin string, took time.Duration) {
	t.Helper()
	t.Logf("browser binary: %s (the call took %s)", bin, took)
	if fi, err := os.Stat(bin); err == nil {
		t.Logf("browser file: mode %v, %d bytes", fi.Mode(), fi.Size())
	}
	for _, p := range []string{
		"/proc/sys/kernel/apparmor_restrict_unprivileged_userns",
		"/proc/sys/kernel/unprivileged_userns_clone",
		"/proc/sys/user/max_user_namespaces",
	} {
		t.Logf("sysctl %s = %q", p, strings.TrimSpace(readProc(p)))
	}
	t.Logf("host refuses the sandbox: %v", userNSRefused(readProc))
	probe := func(args ...string) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second) // hang-guard
		defer cancel()
		var out bytes.Buffer
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Stdout, cmd.Stderr = &out, &out
		start := clock.Real().Now()
		err := cmd.Run()
		tail := out.String()
		if len(tail) > 2000 {
			tail = "..." + tail[len(tail)-2000:]
		}
		t.Logf("probe %v: err=%v elapsed=%s\n%s", args, err, clock.Real().Now().Sub(start), tail)
	}
	probe("--version")
	probe("--headless", "--disable-gpu", "--dump-dom", "about:blank")
	probe("--headless", "--disable-gpu", "--no-sandbox", "--dump-dom", "about:blank")
}

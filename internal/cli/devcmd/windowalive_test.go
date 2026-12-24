package devcmd_test

import (
	"github.com/andrewrong/foreman/internal/cli/devcmd"
	"os/exec"
	"testing"
)

// test:window-process-alive (D-517): liveness is a signal-0 probe of the pid.
func TestWindowProcessAlive(t *testing.T) {
	c := exec.Command("true")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	// A reaped process is gone; pid 0 and -1 name process groups, not a window.
	if devcmd.ProcessAlive(c.Process.Pid) || devcmd.ProcessAlive(0) || devcmd.ProcessAlive(-1) {
		t.Fatal("a pid that is not a running window reported as alive")
	}
}

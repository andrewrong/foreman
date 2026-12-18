package main

import (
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
	if processAlive(c.Process.Pid) || processAlive(0) || processAlive(-1) {
		t.Fatal("a pid that is not a running window reported as alive")
	}
}

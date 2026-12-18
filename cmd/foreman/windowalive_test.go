package main

import (
	"os"
	"os/exec"
	"testing"
)

// test:window-process-alive (D-517): the follower ends with the real window
// process; liveness is a signal-0 probe of the pid.
func TestWindowProcessAlive(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Fatal("this process reported as gone")
	}
	c := exec.Command("true")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	if processAlive(c.Process.Pid) {
		t.Fatal("a reaped process reported as alive")
	}
	if processAlive(0) || processAlive(-1) {
		t.Fatal("pid 0 and -1 name process groups, not a window")
	}
}

package server

import (
	"os"
	"path/filepath"
)

// launchLockName is the launch.lock a session launch holds from the moment it
// starts until its pid is recorded (recover.LockFileName, D-141 1).
const launchLockName = "launch.lock"

// ProbeLaunch marks the pending sessions whose launch is in progress: their
// run directory under home holds the launch lock. Status then says "启动中"
// instead of letting a Run in the middle of its launch look stalled (D-149).
func (st *Status) ProbeLaunch(home string) {
	for i, s := range st.Sessions {
		if s.Status != "pending" {
			continue
		}
		if _, err := os.Stat(filepath.Join(home, "runs", s.RunID, launchLockName)); err == nil {
			st.Sessions[i].Launching = true
		}
	}
}

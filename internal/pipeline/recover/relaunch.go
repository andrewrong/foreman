package recover

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// RelaunchFile in a run directory counts the relaunches of the Run's session
// (D-141 3).
const RelaunchFile = "relaunch.json"

type relaunches struct {
	API int `json:"api"` // reruns after a retryable API error
}

// APIReruns is how often the session of runDir was started again after a
// retryable API error.
func APIReruns(runDir string) int {
	var r relaunches
	if raw, err := os.ReadFile(filepath.Join(runDir, RelaunchFile)); err == nil {
		_ = json.Unmarshal(raw, &r)
	}
	return r.API
}

// PrepareAPIRerun readies runDir for the second launch of its session: the
// logs of the first are kept as api-error-<name>, the rerun is recorded and
// launch.lock and pid.json are dropped, so that the next start is a plain one.
func PrepareAPIRerun(procs Procs, runDir string) error {
	for _, f := range []string{"stdout.log", "stderr.log"} {
		if err := os.Rename(filepath.Join(runDir, f), filepath.Join(runDir, "api-error-"+f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	raw, _ := json.Marshal(relaunches{API: APIReruns(runDir) + 1})
	if err := os.WriteFile(filepath.Join(runDir, RelaunchFile), raw, 0o600); err != nil {
		return err
	}
	return DropLock(procs, runDir)
}

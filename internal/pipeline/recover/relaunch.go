package recover

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/privguard"
)

// Redact is privguard.Redact for the scheduler: failure text that leaves the
// process (a Run note, the owner's report) is redacted first.
func Redact(s string) string { return privguard.Redact(s) }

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

// APIRerunDue is true while a Run that left none of the output files of any
// role (result.json, plan.json, draft.json) has not been rerun yet.
func APIRerunDue(runDir string) bool {
	return APIReruns(runDir) == 0 && NoOutput(runDir)
}

// NoOutput is true for a Run that left none of the output files of any role.
func NoOutput(runDir string) bool {
	for _, f := range []string{"result.json", "plan.json", "draft.json"} {
		if _, err := os.Stat(filepath.Join(runDir, f)); err == nil {
			return false
		}
	}
	return true
}

// PrepareQuotaPause readies runDir of a Run that ended on the usage limit to be
// started again later (D-173): the logs are kept as quota-<name> (the last
// pause only), launch.lock and pid.json are dropped, and no rerun is counted.
func PrepareQuotaPause(procs Procs, runDir string) error {
	return keepLogsAside(procs, runDir, "quota-")
}

// VolumeFile records, in a Run's directory, how often the Run was put back
// because the volume was denied (D-542).
const VolumeFile = "volume.json"

// VolumeRequeues is how many times the Run in runDir was put back because the
// volume was denied.
func VolumeRequeues(runDir string) int {
	raw, err := os.ReadFile(filepath.Join(runDir, VolumeFile))
	if err != nil {
		return 0
	}
	var v struct {
		Requeues int `json:"requeues"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return 0
	}
	return v.Requeues
}

// PrepareVolumePause readies runDir of a Run whose session ended because the
// volume was denied (D-542) to be started again: the logs are kept as
// volume-<name> (the last pause only), the requeue is counted, launch.lock and
// pid.json are dropped. It is not an API rerun and not an infra failure.
func PrepareVolumePause(procs Procs, runDir string) error {
	raw, _ := json.Marshal(map[string]int{"requeues": VolumeRequeues(runDir) + 1})
	if err := os.WriteFile(filepath.Join(runDir, VolumeFile), raw, 0o600); err != nil {
		return err
	}
	return keepLogsAside(procs, runDir, "volume-")
}

func keepLogsAside(procs Procs, runDir, prefix string) error {
	for _, f := range []string{"stdout.log", "stderr.log"} {
		if err := os.Rename(filepath.Join(runDir, f), filepath.Join(runDir, prefix+f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return DropLock(procs, runDir)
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

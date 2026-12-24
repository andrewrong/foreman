package launch

import (
	"context"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/sandbox/reap"
)

// RunRecorded is Run that records the command's process group in runDir while it
// runs (D-600), so a command the daemon's death leaves behind can be found and
// ended by EndStaleGroup. The record is cleared when the command ends, whatever
// the outcome. An empty runDir records nothing.
func (l Launcher) RunRecorded(ctx context.Context, runDir string, pol policy.Policy, argv []string, io IO) (Exit, error) {
	p, err := l.Start(ctx, pol, argv, io)
	if err != nil {
		return Exit{Code: -1}, err
	}
	if pid := p.Pid(); runDir != "" && pid > 1 {
		_ = reap.RecordGroup(runDir, pid) // best effort: the TMPDIR sweep still catches strays
		defer reap.ClearGroup(runDir, pid)
	}
	return p.Wait()
}

// EndStaleGroup kills the group a previous RunRecorded of this runDir left
// running (D-600) and clears its record.
func EndStaleGroup(runDir string) {
	if runDir != "" {
		reap.KillRecordedGroup(runDir)
	}
}

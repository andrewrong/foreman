package check

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// now reads the injected clock; nil is the real one (as for the L0 timeout).
func (e Env) clk() clock.Clock {
	if e.Clock == nil {
		return clock.Real()
	}
	return e.Clock
}

// recordCmdTime appends the wall and CPU time of one finished command to the Run
// directory (D-541 3), for L0 and acceptance alike and whatever the outcome:
// label (no host path, redacted), start, duration, exit. Best effort: a Run
// without a directory or a failed write records nothing and never fails the check.
func recordCmdTime(env Env, j l0Job, prepare bool, argv []string, startedAt, endedAt time.Time, exit launch.Exit, err error) {
	if j.RunDir == "" {
		return
	}
	phase, code := model.CmdPhase(strings.HasPrefix(j.LogFile, "acceptance")), exit.Code
	if err != nil || exit.Signaled {
		code = -1
	}
	var limit int64
	if phase == model.PhaseL0 {
		limit = env.L0Timeout.Milliseconds()
	}
	line, mErr := json.Marshal(model.CmdTime{LimitMS: limit, Phase: phase, Kind: model.CmdKind(argv, prepare), CPUMS: model.CPUMillis(exit.CPU), Label: env.redact(model.CmdLabel(argv)),
		StartMS: startedAt.UnixMilli(), DurMS: endedAt.Sub(startedAt).Milliseconds(), Exit: code})
	if mErr != nil {
		return
	}
	f, oErr := os.OpenFile(filepath.Join(j.RunDir, model.CmdTimesFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if oErr != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

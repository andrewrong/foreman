package bpexec

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// l0Facts reads what the coder's run left about the L0 script: the commands
// that failed in its last run (l0-check.state) and the waiver the result
// signed (result.json l0_waiver). The waiver names the failed commands it
// covers by their name in its reason, as the result check does (D-224 3); the
// machine (B20) then accepts the result only when every failure is covered.
func l0Facts(runDir string) (failed []string, w *blueprint.Waiver) {
	var st struct {
		Pass        bool     `json:"pass"`
		Unavailable string   `json:"unavailable"`
		Failed      []string `json:"failed"`
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "l0-check.state")); err == nil && json.Unmarshal(raw, &st) == nil &&
		!st.Pass && st.Unavailable == "" {
		failed = st.Failed
	}
	var res struct {
		L0Waiver string `json:"l0_waiver"`
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "result.json")); err == nil {
		_ = json.Unmarshal(raw, &res)
	}
	reason := strings.TrimSpace(res.L0Waiver)
	if reason == "" {
		return failed, nil
	}
	w = &blueprint.Waiver{Reason: reason}
	low := strings.ToLower(reason)
	for _, c := range failed {
		if strings.Contains(low, strings.ToLower(c)) {
			w.Commands = append(w.Commands, c)
		}
	}
	return failed, w
}

// recordCheck is what the end of a check Run adds: its command times (D-541 3)
// and, when the project's tests near their timeout, a note about it (D-695).
func (e *Exec) recordCheck(ctx context.Context, tx *sql.Tx, id, runID string) error {
	if err := storeCmdTimes(ctx, tx, runID, e.Host.Dir(runID)); err != nil {
		return err
	}
	return rows.NoteNearTimeout(ctx, tx, model.ProjectOf(id), e.Clock.Now())
}

// storeCmdTimes keeps the slowest command times the check stage left in the
// Run directory on the run row (D-541 3). No file, or nothing readable in it,
// leaves the column NULL: the time report then says the times are unknown.
func storeCmdTimes(ctx context.Context, tx *sql.Tx, runID, dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, model.CmdTimesFile))
	if err != nil {
		return nil
	}
	kept := model.StoreCmdTimes(string(raw), model.StoredCmdTimes)
	if kept == "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE runs SET cmd_times = ? WHERE id = ?`, kept, runID)
	return err
}

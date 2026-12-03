package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
)

// BlueprintScope is the findings scope of a blueprint requirement: the id of
// the pseudo step the scheduler builds the coder's brief for, so the brief's
// "Previous failure" lookup reads these rows like a legacy step's (D-242).
func BlueprintScope(reqID string) string { return reqID + "/S1" }

const maxFindingProblem = 300

// addCheckFinding is the add_findings:check effect (D-242): the failure the
// event carries (gate or failing tests, and the gate's report with files,
// lines and rule names, or the failing command's output) becomes one open
// kind=check finding, redacted (C-09). Older open check findings are closed
// first, so the brief shows only the latest failure.
func addCheckFinding(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) error {
	scope := BlueprintScope(reqID)
	if err := closeCheckFindings(ctx, tx, reqID); err != nil {
		return err
	}
	var round int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(round), 0) + 1 FROM findings WHERE scope = ? AND kind = 'check'`, scope).Scan(&round); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `INSERT INTO id_seq (name, next) VALUES ('finding', 2)
		ON CONFLICT (name) DO UPDATE SET next = next + 1 RETURNING next - 1`).Scan(&n); err != nil {
		return err
	}
	tests := make([]string, 0, len(ev.FailingTests))
	for _, t := range ev.FailingTests {
		tests = append(tests, state.Redact(t))
	}
	raw := ev.LogTail
	if raw == "" {
		raw = ev.Detail // events without a gate report (merge conflict, CI) carry their text here
	}
	problem := "check failed (" + ev.Name + ")"
	if len(tests) > 0 {
		problem = "check failed: " + strings.Join(tests, ", ")
	}
	tj, err := json.Marshal(tests)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO findings (id, req_id, kind, scope, severity, location, failing_tests, log_tail, problem, close_when, status, round)
		VALUES (?, ?, 'check', ?, 'blocking', NULL, ?, ?, ?, 'the failing checks pass', 'open', ?)`,
		fmt.Sprintf("F%d", n), reqID, scope, string(tj), decide.TailLines(state.Redact(raw)), decide.TruncRunes(problem, maxFindingProblem), round)
	return err
}

// closeCheckFindings closes the requirement's open check findings: a passing
// check or CI means the failure they describe was fixed.
func closeCheckFindings(ctx context.Context, tx *sql.Tx, reqID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE findings SET status = 'closed' WHERE scope = ? AND kind = 'check' AND status = 'open'`, BlueprintScope(reqID))
	return err
}

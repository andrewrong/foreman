package bpapply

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
	switch ev.Name {
	case "foreman_defect", "spec_conflict", "unexpected": // a coder-stage hand-off (D-291): the session stopped, no check ran
		return addFailureFinding(ctx, tx, reqID, BlueprintScope(reqID), "the previous coder session stopped without an accepted result",
			"the stop reason is resolved and the acceptance list passes", ev)
	}
	return addFailureFinding(ctx, tx, reqID, BlueprintScope(reqID), "check failed", "the failing checks pass", ev)
}

func addFailureFinding(ctx context.Context, tx *sql.Tx, reqID, scope, what, closeWhen string, ev blueprint.Event) error {
	if err := closeCheckFindingsIn(ctx, tx, scope); err != nil {
		return err
	}
	var round int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(round), 0) + 1 FROM findings WHERE scope = ? AND kind = 'check'`, scope).Scan(&round); err != nil {
		return err
	}
	id, err := nextFindingID(ctx, tx)
	if err != nil {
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
	problem := what + " (" + ev.Name + ")"
	if len(tests) > 0 {
		problem = what + ": " + strings.Join(tests, ", ")
	}
	tj, err := json.Marshal(tests)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO findings (id, req_id, kind, scope, severity, location, failing_tests, log_tail, problem, close_when, status, round)
		VALUES (?, ?, 'check', ?, 'blocking', NULL, ?, ?, ?, ?, 'open', ?)`,
		id, reqID, scope, string(tj), decide.TailLines(state.Redact(raw)), decide.TruncRunes(problem, maxFindingProblem), closeWhen, round)
	return err
}

// closeCheckFindings closes the requirement's open check findings: a passing
// check or CI means the failure they describe was fixed.
func closeCheckFindings(ctx context.Context, tx *sql.Tx, reqID string) error {
	return closeCheckFindingsIn(ctx, tx, BlueprintScope(reqID))
}

func closeCheckFindingsIn(ctx context.Context, tx *sql.Tx, scope string) error {
	_, err := tx.ExecContext(ctx, `UPDATE findings SET status = 'closed' WHERE scope = ? AND kind = 'check' AND status = 'open'`, scope)
	return err
}

const maxFindingCloseWhen = 200

// addReviewFindings is the add_findings effect (D-244): the reviewer's items
// of a review_changes event become open kind=review findings, redacted (C-09),
// which the coder's brief lists under "Open findings" like a legacy step's.
// The reviewer's list replaces the earlier open ones; a verdict of changes
// without items still sends the coder back with one finding, never with none.
func addReviewFindings(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) error {
	scope := BlueprintScope(reqID)
	if err := closeReviewFindings(ctx, tx, reqID); err != nil {
		return err
	}
	var round int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(round), 0) + 1 FROM findings WHERE scope = ? AND kind = 'review'`, scope).Scan(&round); err != nil {
		return err
	}
	items := ev.Findings
	if len(items) == 0 && ev.Name == "bad_result" { // B21: the validator's words, not a reviewer's verdict (D-248)
		items = []blueprint.Finding{{Severity: "blocking", Path: "-", Problem: "your result was rejected: " + firstNonEmpty(ev.Detail, "it is not valid"), CloseWhen: "the result passes the program's validation"}}
	}
	if len(items) == 0 {
		items = []blueprint.Finding{{Severity: "blocking", Path: "-", Problem: "the reviewer asked for changes without itemising them: " + firstNonEmpty(ev.Detail, "see the review"), CloseWhen: "the next review approves"}}
	}
	for _, f := range items {
		if err := insertReviewFinding(ctx, tx, reqID, scope, round, f); err != nil {
			return err
		}
	}
	return nil
}

// nextFindingID allocates the next finding id from the shared sequence.
func nextFindingID(ctx context.Context, tx *sql.Tx) (string, error) {
	var n int
	err := tx.QueryRowContext(ctx, `INSERT INTO id_seq (name, next) VALUES ('finding', 2)
		ON CONFLICT (name) DO UPDATE SET next = next + 1 RETURNING next - 1`).Scan(&n)
	return fmt.Sprintf("F%d", n), err
}

func insertReviewFinding(ctx context.Context, tx *sql.Tx, reqID, scope string, round int, f blueprint.Finding) error {
	id, err := nextFindingID(ctx, tx)
	if err != nil {
		return err
	}
	sev := f.Severity
	if sev != "minor" {
		sev = "blocking"
	}
	loc, err := json.Marshal(map[string]any{"path": state.Redact(firstNonEmpty(f.Path, "-")), "line": f.Line})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO findings (id, req_id, kind, scope, severity, location, problem, close_when, status, round)
		VALUES (?, ?, 'review', ?, ?, ?, ?, ?, 'open', ?)`,
		id, reqID, scope, sev, string(loc),
		decide.TruncRunes(state.Redact(f.Problem), maxFindingProblem),
		decide.TruncRunes(state.Redact(firstNonEmpty(f.CloseWhen, "the next review approves")), maxFindingCloseWhen), round)
	return err
}

// addDenialFinding is the inject_denial effect (B16): the owner's refusal of
// the access the coder asked for reaches it as an open finding of its brief.
func addDenialFinding(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event) error {
	text := firstNonEmpty(ev.Detail, "the owner denied the access you asked for; carry on without it")
	return insertReviewFinding(ctx, tx, reqID, BlueprintScope(reqID), 0, blueprint.Finding{Severity: "blocking", Path: "-", Problem: text, CloseWhen: "the work is done without the denied access"})
}

// closeReviewFindings closes the requirement's open review findings: an
// approving review means the items it was shown were fixed.
func closeReviewFindings(ctx context.Context, tx *sql.Tx, reqID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE findings SET status = 'closed' WHERE scope = ? AND kind = 'review' AND status = 'open'`, BlueprintScope(reqID))
	return err
}

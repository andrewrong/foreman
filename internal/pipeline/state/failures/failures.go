// Package failures reads the check failures a requirement has recorded
// (kind=check findings) and what can be said about them: signatures, repeats
// and the restatement of earlier privguard refusals (D-138, D-160). It only
// reads work.db; state, the scheduler and the lifecycle share it.
package failures

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/privguard"
)

// PrivacyCheck is the failing-check name of a privguard refusal (the check
// stage and the push gate both use it).
const PrivacyCheck = "privguard"

// Line is one recorded check failure of a requirement.
type Line struct {
	ID, StepID, Signature, Reason, Status string
	Tests                                 []string
	Tail                                  string
}

// Querier is the read side shared by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Of returns the kind=check findings of a requirement, oldest first, closed
// ones included: a failure that was fixed and came back is still a repeat.
func Of(ctx context.Context, q Querier, reqID string) ([]Line, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, scope, failing_tests, COALESCE(log_tail, ''), status FROM findings
		WHERE req_id = ? AND kind = 'check' ORDER BY CAST(SUBSTR(id, 2) AS INTEGER)`, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Line
	for rows.Next() {
		var f Line
		var tests, tail string
		if err := rows.Scan(&f.ID, &f.StepID, &tests, &tail, &f.Status); err != nil {
			return nil, err
		}
		var names []string
		if err := json.Unmarshal([]byte(tests), &names); err != nil {
			return nil, err
		}
		f.Signature = decide.FailureSignature(names, tail)
		f.Reason = decide.FailureReason(tail)
		f.Tests, f.Tail = names, tail
		out = append(out, f)
	}
	return out, rows.Err()
}

// PrivacyTails returns the log tails of the privguard refusals among lines.
func PrivacyTails(lines []Line) []string {
	var all []string
	for _, f := range lines {
		if len(f.Tests) > 0 && f.Tests[0] == PrivacyCheck {
			all = append(all, f.Tail)
		}
	}
	return all
}

// PrivacyRestatement lists the refusals a requirement had before for the file
// and rule of the open privguard finding (its log tail), for the coder's next
// context (D-160). The open finding itself, the newest, is not one of them.
func PrivacyRestatement(ctx context.Context, q Querier, reqID, tail string) ([]string, error) {
	fails, err := Of(ctx, q, reqID)
	if err != nil {
		return nil, err
	}
	all := PrivacyTails(fails)
	for j := len(all) - 1; j >= 0; j-- {
		if all[j] == tail {
			all = all[:j]
			break
		}
	}
	again := privguard.Restate(privguard.Repeats(all, tail))
	for i, line := range again {
		again[i] = faillog.WithoutMarkAdvice(line)
	}
	return again, nil
}

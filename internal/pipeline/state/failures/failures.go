// Package failures reads the check failures a requirement has recorded
// (kind=check findings) and what can be said about them: signatures, repeats
// and the restatement of earlier privguard refusals (D-138, D-160). It only
// reads work.db; state, the scheduler and the lifecycle share it.
package failures

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/privguard"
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
func PrivacyTails(lines []Line) []string { return privacyTails(lines, true) }

// LivePrivacyTails is PrivacyTails without the refusals the owner already
// answered with a retry (AckPrivacy): those are not counted as repeats again.
func LivePrivacyTails(lines []Line) []string { return privacyTails(lines, false) }

func privacyTails(lines []Line, acked bool) []string {
	var all []string
	for _, f := range lines {
		if len(f.Tests) > 0 && f.Tests[0] == PrivacyCheck && (acked || f.Status != StatusAcked) {
			all = append(all, f.Tail)
		}
	}
	return all
}

// StatusAcked is the findings.status of a privguard refusal the owner has
// answered with a retry (D-160).
const StatusAcked = "rejected"

// privacyAskWhat is the question of the owner ask of a repeated refusal; it
// is how AckPrivacy recognises that ask.
const privacyAskWhat = "privguard 再次拒绝同一文件的同一规则，需要你决定如何处理"

// Execer is the write side of *sql.Tx.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// AckPrivacy runs when the owner answers an ask: if it was the repeated
// privguard refusal ask and the answer is a retry, the requirement's privguard
// findings are marked acknowledged, so the retry's own refusal counts as a new
// one, goes to the coder and is not asked about again before it ran (D-160).
func AckPrivacy(ctx context.Context, x Execer, reqID, askID, answer string) error {
	if answer != "resume" && answer != "retry" {
		return nil
	}
	_, err := x.ExecContext(ctx, `UPDATE findings SET status = ? WHERE req_id = ? AND kind = 'check'
		AND status <> ? AND json_extract(failing_tests, '$[0]') = ?
		AND EXISTS (SELECT 1 FROM asks WHERE id = ? AND what = ?)`,
		StatusAcked, reqID, StatusAcked, PrivacyCheck, askID, privacyAskWhat)
	return err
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
	return privguard.Restate(privguard.Repeats(all, tail)), nil
}

// PrivacyAsk is the owner ask of a privguard refusal that repeats (D-160). It
// names file, line and rule, never the matched text, and offers only what the
// spec allows (no path or fingerprint exemption exists for P2): retry with the
// data replaced, or end the requirement.
func PrivacyAsk(stepID string, reps []privguard.Repeat) *decide.AskContent {
	facts := make([]decide.AskFact, 0, len(reps))
	for _, r := range reps {
		where := r.File
		if r.Line > 0 {
			where += ":" + strconv.Itoa(r.Line)
		}
		facts = append(facts, decide.AskFact{
			Text:   fmt.Sprintf("%s 命中 %s 规则 %s（此前已被拒绝 %d 次；不显示匹配内容）", where, r.Rule, r.Kind, r.Times),
			Source: "privguard 拒绝记录 " + stepID,
		})
	}
	return &decide.AskContent{
		HItem:     "H6",
		Title:     "隐私闸门反复拒绝同一处",
		Situation: "步骤 " + stepID + " 的改动再次被 privguard 拒绝，文件与规则和此前相同。再派 coder 重试多半重复同样的错误，已暂停。",
		Facts:     facts,
		Inferred: []string{
			"多半是测试夹具或快照里的哈希、编号被当成敏感串（误报）；P2 不允许按路径或指纹豁免，只能改数据，或在该行加行内标记 privguard:allow <原因>（原因须先登记在 .privguard/allow.yaml）",
		},
		What:    privacyAskWhat,
		Changes: "重试：先对原改动重新检查一次（规则或环境已变则直接通过，不派 coder）；仍被拒绝才派 coder，带规则说明与重复拒绝的提示改一次；终止：关闭该需求",
		Checked: "状态机行 S50d、S31d、S60d（D-160）",
		Options: []decide.AskOption{
			{ID: "resume", Label: "重试（替换数据）", Effect: "先重新检查原改动；仍被拒绝才派 coder 带规则说明重试"},
			{ID: "drop", Label: "终止需求"},
		},
		Recommended: "resume",
	}
}

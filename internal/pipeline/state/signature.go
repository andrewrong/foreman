package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/privguard"
)

// Repeat guard values (state-machine.yaml, dim repeat): the failure signature
// of an l1_fail / check_fail event is new in the requirement, or was seen
// before (D-138 1).
const (
	RepeatNew  = "new"
	RepeatSeen = "seen"
	// RepeatHeld is a failure with the signature of the foreman defect a
	// requirement was resumed from: the foreman fix did not help (D-138 2).
	RepeatHeld = "held"
	// RepeatPrivacy is a privguard refusal of a file and rule the requirement
	// was already refused for: another coder attempt cannot fix it without the
	// owner (D-142).
	RepeatPrivacy = "privacy"
)

// PrivacyCheck is the failing-check name of a privguard refusal (the check
// stage and the push gate both use it).
const PrivacyCheck = "privguard"

var (
	hexRunRE   = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
	digitsRE   = regexp.MustCompile(`[0-9]+`)
	reasonHint = regexp.MustCompile(`(?i)fail|error|panic|expected|missing|must|cannot|undefined|denied|invalid`)
)

const maxSignature = 200

// FailureReason is the first failure reason of a log tail: the first line that
// reads like a failure, else the first non-blank line. Digits and commit
// hashes are stripped so that the same failure on another commit or at
// another time reads the same.
func FailureReason(logTail string) string {
	first := ""
	for _, l := range strings.Split(logTail, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if first == "" {
			first = l
		}
		if reasonHint.MatchString(l) {
			first = l
			break
		}
	}
	first = hexRunRE.ReplaceAllString(first, "")
	first = digitsRE.ReplaceAllString(first, "")
	first = strings.Join(strings.Fields(first), " ")
	return truncRunes(first, maxSignature)
}

// FailureSignature is the failing check name plus the first failure reason
// (D-138 1). Two failures of one requirement with the same signature are the
// same failure.
func FailureSignature(failingTests []string, logTail string) string {
	name := "check"
	if len(failingTests) > 0 && failingTests[0] != "" {
		name = failingTests[0]
	}
	return name + ": " + FailureReason(logTail)
}

// FailureLine is one recorded check failure of a requirement.
type FailureLine struct {
	ID, StepID, Signature, Reason string
	Tests                         []string
	Tail                          string
}

// Querier is the read side shared by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// RequirementFailures returns the kind=check findings of a requirement, oldest
// first, closed ones included: a failure that was fixed and came back is still
// a repeat.
func RequirementFailures(ctx context.Context, q Querier, reqID string) ([]FailureLine, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, scope, failing_tests, COALESCE(log_tail, '') FROM findings
		WHERE req_id = ? AND kind = 'check' ORDER BY CAST(SUBSTR(id, 2) AS INTEGER)`, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FailureLine
	for rows.Next() {
		var f FailureLine
		var tests, tail string
		if err := rows.Scan(&f.ID, &f.StepID, &tests, &tail); err != nil {
			return nil, err
		}
		var names []string
		if err := json.Unmarshal([]byte(tests), &names); err != nil {
			return nil, err
		}
		f.Signature = FailureSignature(names, tail)
		f.Reason = FailureReason(tail)
		f.Tests, f.Tail = names, tail
		out = append(out, f)
	}
	return out, rows.Err()
}

// repeatOf computes the repeat guard of an l1_fail / check_fail event from
// the findings already stored for the requirement. The event's own text goes
// through the same redaction and cut as the finding it is about to become, so
// both sides of the comparison see the same text.
func (c *txc) repeatOf() (string, error) {
	prior, err := RequirementFailures(c.ctx, c.tx, c.req.id)
	if err != nil {
		return "", err
	}
	tests := make([]string, 0, len(c.ev.FailingTests))
	for _, t := range c.ev.FailingTests {
		tests = append(tests, privguard.Redact(t))
	}
	sig := FailureSignature(tests, tailLines(privguard.Redact(c.ev.LogTail)))
	c.failSig = sig
	if f := c.req.foreman; f != nil && f.Resumed && f.Signature == sig {
		return RepeatHeld, nil
	}
	if len(tests) > 0 && tests[0] == PrivacyCheck {
		// Every privguard refusal opens with the same line, so the signature
		// cannot tell two refusals apart: compare the files and rules instead.
		var earlier []string
		for _, p := range prior {
			if len(p.Tests) > 0 && p.Tests[0] == PrivacyCheck {
				earlier = append(earlier, p.Tail)
			}
		}
		tail := tailLines(privguard.Redact(c.ev.LogTail))
		if reps := privguard.Repeats(earlier, tail); len(reps) > 0 {
			c.repeatSig = sig
			if c.ev.Ask == nil {
				c.ev.Ask = privacyAsk(c.step.id, reps)
			}
			if c.ev.Detail == "" {
				c.ev.Detail = "privguard refused the same file and rule again"
			}
			return RepeatPrivacy, nil
		}
		return RepeatNew, nil
	}
	for _, p := range prior {
		if p.Signature == sig {
			c.repeatSig = sig
			return RepeatSeen, nil
		}
	}
	return RepeatNew, nil
}

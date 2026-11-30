package sched

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// failureOf builds the coder's "Previous failure"; for a privguard refusal it
// restates the files and rules refused earlier (D-160).
func (s *Scheduler) failureOf(ctx context.Context, reqID string, tests []string, tail string) (*Failure, error) {
	f := &Failure{FailingTests: tests, LogTail: tail}
	if len(tests) == 0 || tests[0] != state.PrivacyCheck {
		return f, nil
	}
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) (err error) {
		f.Repeats, err = state.PrivacyRestatement(ctx, tx, reqID, tail)
		return err
	})
	return f, err
}

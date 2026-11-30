package sched

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// failureOf builds the coder's "Previous failure" from the open check finding.
// When the finding is a privguard refusal, the files and rules that the
// requirement was already refused for earlier are restated explicitly
// (D-142): the coder repeated the same mistake when the refusal only listed
// them.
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

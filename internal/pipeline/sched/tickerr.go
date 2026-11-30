package sched

import (
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// repeatedTickErr (D-149): the second identical Tick error in a row of a check
// or merge step becomes an infra event (S71) instead of another log line.
func (s *Scheduler) repeatedTickErr(st stepRow, err error) *model.Event {
	if st.State != "running" || (st.Stage != "check" && st.Stage != "merge") {
		return nil
	}
	text := recover.Redact(err.Error())
	if !s.tickErrs.Failed(st.ID, state.FailureSignature([]string{"tick"}, text), 2) {
		return nil
	}
	return &model.Event{Name: model.EventInfra, Detail: model.TickErrorPrefix + text}
}

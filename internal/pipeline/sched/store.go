package sched

import (
	"context"

	rw "github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

func (s *Scheduler) loadReq(ctx context.Context, id string) (reqRow, error) {
	return rw.LoadReq(ctx, s.d.DB, id)
}

func (s *Scheduler) loadStep(ctx context.Context, id string) (stepRow, error) {
	return rw.LoadStep(ctx, s.d.DB, id)
}

func (s *Scheduler) stepsOf(ctx context.Context, reqID string) ([]stepRow, error) {
	return rw.StepsOf(ctx, s.d.DB, reqID)
}

func (s *Scheduler) currentRun(ctx context.Context, stepID string) (runRow, bool, error) {
	return rw.CurrentRun(ctx, s.d.DB, stepID)
}

func (s *Scheduler) lastCheckFailure(ctx context.Context, stepID string) (tests []string, tail string, ok bool, err error) {
	return rw.LastCheckFailure(ctx, s.d.DB, stepID)
}

func (s *Scheduler) priorAttempts(ctx context.Context, stepID string) ([]Attempt, error) {
	return rw.PriorAttempts(ctx, s.d.DB, stepID)
}

func (s *Scheduler) openReviewFindings(ctx context.Context, stepID string) ([]FindingLine, error) {
	return rw.OpenReviewFindings(ctx, s.d.DB, stepID)
}

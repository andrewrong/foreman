package sched

import (
	"context"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func (s *Scheduler) wakeQueued(ctx context.Context) (bool, error) {
	steps, err := s.stepsIn(ctx, "queued")
	if err != nil {
		return false, err
	}
	return rows.WakeQueued(ctx, s.d.Clock.Now(), steps, func(ctx context.Context, id string) (bool, error) {
		out, err := s.apply(ctx, id, state.Event{Name: model.EventDeadlinePassed})
		return out.Ignored, err
	})
}

func (s *Scheduler) wakeHolds(ctx context.Context) (bool, error) {
	return rows.WakeHolds(ctx, s.d.DB, s.d.Clock.Now(), s.serves, func(ctx context.Context, id string) (bool, error) {
		ro, err := s.d.Engine.TransitionReq(ctx, s.d.DB, id, state.Event{Name: model.EventDeadlinePassed})
		return ro.Ignored, err
	})
}

package sched

import (
	"context"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// requeueOnVolume is the volume-loss path for stages that are not sessions
// (D-542 1): an L0 check or merge that failed with an infra event, and any
// stage whose setup (session repo, worktree) failed with an error, while the
// daemon's own probe is denied, is not the step's fault. The Run goes back to
// pending and nothing reaches the step, so no infra count or attempt is spent;
// the same bound as for sessions ends a flapping volume in the ordinary path.
// Sessions of the code and review stages end in pauseOnVolume.
func (s *Scheduler) requeueOnVolume(ctx context.Context, st stepRow, run runRow, out model.Outcome) model.Outcome {
	ask := s.d.Watch.VolumeText
	if ask == nil {
		return out
	}
	var text string
	switch {
	case out.Err != nil:
		text = out.Err.Error()
	case out.Event != nil && out.Event.Name == model.EventInfra && st.Stage != "code" && st.Stage != "review":
		text = out.Event.Detail + "\n" + out.Event.LogTail
	default:
		return out
	}
	dir := s.runDir(run.ID)
	if recover.VolumeRequeues(dir) >= volumeRequeueMax {
		return out
	}
	why, ok := ask(ctx, text)
	if !ok {
		return out
	}
	if err := s.requeueForVolume(ctx, run.ID, st.ID, dir, why); err != nil {
		s.logf("run %s: volume requeue failed: %v", run.ID, err)
		return out
	}
	return model.Outcome{Idle: true}
}

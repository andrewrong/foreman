package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func TestNewReportsEveryMissingDependency(t *testing.T) {
	_, err := New(Deps{})
	if err == nil {
		t.Fatal("New accepted empty deps")
	}
	for _, name := range []string{"DB", "Engine", "Clock", "Gate", "Meters", "Home", "Forge", "Workspace", "Procs", "Code", "Review", "Check", "Integrate", "Merge"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
}

// countingStage is a SessionStage that only counts launches.
type countingStage struct{ starts int }

func (c *countingStage) Timeout() time.Duration { return time.Minute }
func (c *countingStage) Start(context.Context, SessionJob, func() error) (Proc, error) {
	c.starts++
	return nil, nil
}
func (c *countingStage) Collect(context.Context, SessionJob, Proc, bool) (model.Event, error) {
	return model.Event{}, nil
}

// noPids is a recover.Procs without any process.
type noPids struct{}

func (noPids) ReadPid(string) (recover.PidFile, bool, error) { return recover.PidFile{}, false, nil }
func (noPids) Alive(recover.PidFile) bool                    { return false }
func (noPids) ForgetPid(string) error                        { return nil }
func (noPids) KillRun(string) ([]int, error)                 { return nil, nil }

// A session that is already starting must not be launched again by polls: a
// stage that hands out one script per launch would otherwise be drained.
func TestDriveSessionPollsDoNotRelaunch(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	if err := recover.TakeLock(dir, clk.Now(), 1); err != nil {
		t.Fatal(err)
	}
	stage := &countingStage{}
	s := &Scheduler{d: Deps{Clock: clk, Procs: noPids{}}}
	job := SessionJob{RunID: "r1", Role: RoleCoder, StepID: "S1", RunDir: dir}
	for i := 0; i < 3; i++ {
		_, done, err := s.driveSession(context.Background(), stage, job)
		if err != nil || done {
			t.Fatalf("poll %d: done=%v err=%v, want a session still starting", i, done, err)
		}
	}
	if stage.starts != 0 {
		t.Errorf("stage started %d times while polling a starting session, want 0", stage.starts)
	}
}

func TestSingleStepGuard(t *testing.T) {
	step := func(typ, state string) stepRow { return stepRow{Type: typ, State: state} }
	cases := []struct {
		name  string
		steps []stepRow
		want  string
	}{
		{"one done build plus integrate", []stepRow{step("build", "done"), step("integrate", "waiting")}, "one"},
		{"two builds", []stepRow{step("build", "done"), step("build", "done"), step("integrate", "waiting")}, "many"},
		{"a fix step", []stepRow{step("build", "done"), step("fix", "done"), step("integrate", "waiting")}, "many"},
		{"build not done", []stepRow{step("build", "running"), step("integrate", "waiting")}, "many"},
		{"dropped build ignored", []stepRow{step("build", "done"), step("build", "dropped"), step("integrate", "waiting")}, "one"},
	}
	for _, c := range cases {
		if got := singleStep(c.steps); got != c.want {
			t.Errorf("%s: single_step = %s, want %s", c.name, got, c.want)
		}
	}
}

// failingStage takes the launch lock and then fails to launch, like a launcher
// binary that cannot be executed.
type failingStage struct{ countingStage }

func (f *failingStage) Start(_ context.Context, _ SessionJob, lock func() error) (Proc, error) {
	f.starts++
	if err := lock(); err != nil {
		return nil, err
	}
	return nil, errors.New("fork/exec ./bin/foreman: no such file or directory")
}

// A session that can never be launched must end as infra after the retry the
// reconciler allows, instead of being relaunched on every Tick with its Run
// left running (2026-11-30: keeper started foremand as ./bin/foreman).
func TestSessionLaunchFailureEndsAsInfra(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stage := &failingStage{}
	s := &Scheduler{d: Deps{Clock: clk, Procs: noPids{}}}
	job := SessionJob{RunID: "r1", Role: RoleCoder, StepID: "S1", RunDir: dir}
	drive := func() (model.Event, bool, error) { return s.driveSession(context.Background(), stage, job) }

	if _, done, err := drive(); err == nil || done {
		t.Fatalf("first launch: done=%v err=%v, want the launch error", done, err)
	}
	if _, done, err := drive(); err != nil || done || stage.starts != 1 {
		t.Fatalf("poll inside the start grace: done=%v err=%v starts=%d, want a wait without a relaunch", done, err, stage.starts)
	}
	clk.Advance(recover.StartGrace + time.Second)
	if _, done, err := drive(); err == nil || done || stage.starts != 2 {
		t.Fatalf("after the grace: done=%v err=%v starts=%d, want exactly one retry", done, err, stage.starts)
	}
	clk.Advance(recover.StartGrace + time.Second)
	ev, done, err := drive()
	if err != nil || !done || ev.Name != model.EventInfra {
		t.Fatalf("after the retry failed: ev=%q done=%v err=%v, want infra", ev.Name, done, err)
	}
	if stage.starts != 2 {
		t.Errorf("stage started %d times, want 2", stage.starts)
	}
}

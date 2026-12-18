package sched

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:sched-observes-quota-windows (D-515 2): a live session's stream is
// handed to the quota observer when it has grown, not on every Tick, and once
// more when the session has ended (its last events may arrive with the exit).
func TestSchedObservesQuotaWindows(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "stdout.log")
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	pids := &livePids{}
	var seen []string
	s := &Scheduler{d: Deps{DB: workDB(t, clk), Clock: clk, Procs: pids, Watch: RunWatch{
		Windows: func(runDir string) { seen = append(seen, runDir) }}}}
	stage := &timeoutStage{}
	job := SessionJob{RunID: "r8", StepID: "R-1/S1", Role: RoleCoder, RunDir: dir}
	drive := func() {
		t.Helper()
		if _, _, err := s.driveSession(context.Background(), stage, job); err != nil {
			t.Fatal(err)
		}
	}

	drive() // no stdout.log yet
	if len(seen) != 0 {
		t.Fatalf("observed an empty stream: %v", seen)
	}
	appendTo(t, log, "{\"type\":\"rate_limit_event\"}\n")
	drive()
	drive() // unchanged
	if len(seen) != 1 || seen[0] != dir {
		t.Fatalf("after one growth: %v", seen)
	}
	appendTo(t, log, "{\"type\":\"assistant\"}\n")
	drive()
	if len(seen) != 2 {
		t.Fatalf("after second growth: %v", seen)
	}
	appendTo(t, log, "{\"type\":\"result\"}\n")
	pids.killed++ // the session exits
	drive()
	if len(seen) != 3 {
		t.Fatalf("at exit: %v", seen)
	}
	if len(s.quotaSeen) != 0 {
		t.Fatalf("an ended session is still tracked: %v", s.quotaSeen)
	}
}

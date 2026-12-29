package sched

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// A live session that delivered its result is ended after the grace (D-689):
// its processes are stopped and the result is ingested, not a timeout. A new
// turn, a rewritten result and any role but the reviewer keep it alive.
func TestDeliveredSessionIsEnded(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	pids := &livePids{}
	delivered := false
	s := &Scheduler{d: Deps{DB: workDB(t, clk), Clock: clk, Procs: pids, Watch: RunWatch{
		Delivered: func(SessionJob) bool { return delivered }}}}
	stage := &timeoutStage{}
	job := SessionJob{RunID: "r7", StepID: "R-1/S1", Role: RoleReviewer, RunDir: dir}
	drive := func() (model.Event, bool) {
		t.Helper()
		ev, done, err := s.driveSession(context.Background(), stage, job)
		if err != nil {
			t.Fatal(err)
		}
		return ev, done
	}
	left := func(why string) {
		t.Helper()
		if _, done := drive(); done || pids.killed != 0 {
			t.Fatalf("%s: done=%v killed=%d, want the session left alone", why, done, pids.killed)
		}
	}
	result, log := filepath.Join(dir, "result.json"), filepath.Join(dir, "stdout.log")

	appendTo(t, log, "a\n")
	left("no result yet")
	clk.Advance(time.Hour)
	left("still no result")

	appendTo(t, result, "{}")
	delivered = true
	left("just delivered")
	clk.Advance(59 * time.Second)
	left("within the grace")

	delivered = false // a new turn: the background command came back
	appendTo(t, log, "b\n")
	clk.Advance(time.Minute)
	left("working again")

	delivered = true
	appendTo(t, log, "c\n")
	left("delivered again")
	clk.Advance(50 * time.Second)
	appendTo(t, result, " ") // rewritten
	left("result rewritten")
	clk.Advance(50 * time.Second)
	appendTo(t, log, "background progress\n") // output that is no new turn
	left("50 seconds after the rewrite")
	clk.Advance(10 * time.Second)
	ev, done := drive()
	if !done || ev.Name != model.EventRunOK || pids.killed == 0 {
		t.Fatalf("event %q done=%v killed=%d, want the result ingested and the session stopped", ev.Name, done, pids.killed)
	}

	// A coder may hold a valid interim result while it waits for a background
	// test, after which it still fixes and commits: it is never ended early.
	for _, role := range []string{RoleCoder, "planner"} {
		job.RunID, job.Role, pids.killed = "r-"+role, role, 0
		left(role + " just delivered")
		clk.Advance(time.Hour)
		left(role + " keeps its own end")
	}

	if _, err := os.Stat(result); err != nil {
		t.Fatal(err)
	}
}

package app

import (
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
)

// test:scheduler-starts-nothing-while-draining (D-139): while keeper's drain
// marker is unexpired the daemon starts no new session; an expired marker, a
// removed one or an unreadable one does not hold anything back.
func TestSchedulerStartsNothingWhileDraining(t *testing.T) {
	r := newHealthRig(t)
	r.submit("R-a-1")
	mark := deploy.Drain{Service: "foreman", SHA: "abc1234567", Deadline: r.clk.Now().Add(deploy.DrainMax)}
	if err := deploy.WriteDrain(r.home, mark); err != nil {
		t.Fatal(err)
	}
	r.tick()
	r.tick()
	if r.a.starts != 0 || r.stepState("R-a-1/S1") != "queued" {
		t.Fatalf("a session started while draining: %d starts, step %s", r.a.starts, r.stepState("R-a-1/S1"))
	}
	r.clk.Advance(deploy.DrainMax) // keeper died: the marker is still there but past its deadline
	r.tick()
	if r.a.starts != 1 {
		t.Fatalf("an expired marker still holds dispatch: %d starts", r.a.starts)
	}
}

package bpfault

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// TestBlueprintDeliveredReviewIsEnded: a reviewer that wrote its result and
// ended its turn, but whose process stays up (a render left in the background),
// is ended after the grace and its approval counts (D-689).
func TestBlueprintDeliveredReviewIsEnded(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	dir := t.TempDir()
	said, never := filepath.Join(dir, "said"), filepath.Join(dir, "never")
	for _, f := range []string{said, never} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	review := ReviewerSays("approve", "", 0)
	review.Actions[len(review.Actions)-1].Finish.Turns = 7 // the result event ends the turn
	review.Actions = append(review.Actions, scripted.Action{Write: &scripted.Write{Path: said, Content: "x", NonAtomic: true}}, scripted.Action{Block: never})
	q.Push(api.RoleCoder, CoderCommits("add sum", OkFiles()))
	q.Push(api.RoleReviewer, review)
	_, a, clk, _ := WorldTuned(t, q, func(*app.Config) {})
	InsertBlueprintReq(t, a)
	for i := 0; i < 80 && q.Launches(api.RoleReviewer) == 0; i++ {
		if err := BpTick(t, a, clk, false); err != nil {
			t.Fatal(err)
		}
		WaitSessionsOrLaunch(a, q.FirstLaunch(api.RoleReviewer))
	}
	if q.Launches(api.RoleReviewer) != 1 {
		t.Fatal("the reviewer session did not start")
	}
	if _, err := os.ReadFile(said); err != nil { // returns once the result event is out
		t.Fatal(err)
	}
	status := func() (s string) {
		Query(t, a, `SELECT status || ':' || COALESCE(outcome, '') FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer'`, &s)
		return s
	}
	_ = BpTick(t, a, clk, false) // the scheduler sees the delivered result
	clk.Advance(30 * time.Second)
	_ = BpTick(t, a, clk, false)
	if st := status(); st != "running:" {
		t.Fatalf("reviewer run %q within the grace, want it left alone", st)
	}
	clk.Advance(31 * time.Second)
	_ = BpTick(t, a, clk, false)
	if st := status(); st != "ended:ok" {
		t.Fatalf("reviewer run %q after the grace, want ended:ok", st)
	}
	var turns int
	Query(t, a, `SELECT json_extract(usage, '$.turns') FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer'`, &turns)
	if turns != 7 {
		t.Errorf("turns %d, want the 7 of the result event", turns)
	}
	DriveBlueprint(t, a, clk, 160, "done")
}

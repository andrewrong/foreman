package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-acceptance-missing-test-reaches-coder (D-272): the acceptance
// command is `go test -run 'TestSum|TestPhantom'` and the coder
// wrote only TestSum. go exits 0 for that, but the check stage fails the item
// and the resumed coder's brief lists the missing name under "Previous
// failure" with the failing item id. D-302: the first coder's context.md already
// names TestSum and TestPhantom under the item, and the finding reads "no test
// matches -run TestPhantom; name your test TestPhantom".
func TestBlueprintAcceptanceMissingTestReachesCoder(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	fix := CoderCommits("touch Sum", map[string]string{"sum.go": SumGo + "// round two\n"})
	fix.NeedFresh = true // every repair round starts a new session (D-301)
	q.Push(api.RoleCoder, fix)
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertAcceptanceCommandReq(t, a, "go test ./... -run 'TestSum|TestPhantom'")
	contexts := map[string]string{}
	collect := CollectContexts(f, contexts)
	for tick := 0; tick < 200 && q.Launches(api.RoleCoder) < 2; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		collect()
	}
	if q.Launches(api.RoleCoder) != 2 {
		t.Fatalf("%d coder launches, want 2: the vacuous acceptance pass was not refused", q.Launches(api.RoleCoder))
	}
	var first, second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &first)
	if got := Sections(contexts[first])["Current step "+ReqID+"/S1"]; !strings.Contains(got, "selects tests: TestSum, TestPhantom; name your tests so this command selects them") {
		t.Errorf("first coder's Current step lacks the selected test names:\n%s", got)
	}
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	failure := Sections(contexts[second])["Previous failure"]
	for _, want := range []string{"acceptance-A1", "no test matches -run TestPhantom; name your test TestPhantom "} {
		if !strings.Contains(failure, want) {
			t.Errorf("second coder's Previous failure lacks %q:\n%s", want, failure)
		}
	}
}

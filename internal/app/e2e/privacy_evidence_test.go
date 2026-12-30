package e2e

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// TestBlueprintPrivacyGateRunsRecorded: the check stage's scan and the push
// gate of a requirement each leave a record naming the requirement; the check
// stage's names the step (D-692).
func TestBlueprintPrivacyGateRunsRecorded(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	var mu sync.Mutex
	var lines []string
	_, a, clk, _ := WorldTuned(t, q, func(c *app.Config) {
		c.SessionMaxTurns = 50
		c.Logf = func(format string, args ...any) {
			if s := fmt.Sprintf(format, args...); strings.HasPrefix(s, "privacy gate: ") {
				mu.Lock()
				defer mu.Unlock()
				lines = append(lines, s)
			}
		}
	})
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "done")
	mu.Lock()
	defer mu.Unlock()
	var checked, pushed bool
	for _, l := range lines {
		if !strings.Contains(l, "project=p requirement="+ReqID+" ") || !strings.Contains(l, "result=clean") {
			t.Errorf("record = %q", l)
		}
		if strings.Contains(l, " step= ") {
			pushed = true
		} else {
			checked = true
		}
	}
	if !checked || !pushed {
		t.Errorf("check stage recorded %v, push recorded %v: %q", checked, pushed, lines)
	}
}

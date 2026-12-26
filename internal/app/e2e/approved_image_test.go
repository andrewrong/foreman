package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-approved-image-reaches-done (D-636): through the composed
// daemon, an unapproved image is refused with its path and hash in what the
// next session reads; once the list in force holds it, without a restart, the
// same requirement is merged.
func TestBlueprintApprovedImageReachesDone(t *testing.T) {
	t.Parallel()
	body := "GIF89a" + strings.Repeat("\x00", 70<<10)
	sum := sha256.Sum256([]byte(body))
	sha := hex.EncodeToString(sum[:])
	files := OkFiles()
	files["docs/diagrams/a.gif"] = body
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", files))
	q.Push(api.RoleCoder, CoderCommits("note Sum", map[string]string{"sum.go": SumGo + "// done\n"}))
	q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
	// The fake repository's workflow has its row, so the project stays served.
	ci := []schema.CICheck{{Workflow: "secrets.yml", Job: "scan", Waive: "runs only on GitHub"}}
	var live atomic.Pointer[schema.Project]
	live.Store(&schema.Project{CI: ci})
	f, a, clk, _ := WorldTuned(t, q, func(c *app.Config) {
		c.CILive = func(string) schema.Project { return *live.Load() }
		c.SessionMaxTurns = 50
	})
	InsertBlueprintReq(t, a)
	want := `path = "docs/diagrams/a.gif", sha256 = "` + sha + `"`
	seen := map[string]string{}
	collect := CollectContexts(f, seen)
	told := func() bool {
		for _, c := range seen {
			if strings.Contains(c, want) {
				return true
			}
		}
		return false
	}
	for tick := 0; tick < 40 && !told(); tick++ {
		if err := BpTick(t, a, clk, true); err != nil {
			t.Fatal(err)
		}
		collect()
	}
	if !told() {
		var bp string
		Query(t, a, `SELECT bp FROM requirements WHERE id = 'R-m1'`, &bp)
		t.Fatalf("no session was told %s; bp=%s", want, bp)
	}
	live.Store(&schema.Project{CI: ci, ApprovedImages: []schema.ApprovedImage{{Path: "docs/diagrams/a.gif", SHA256: sha}}})
	DriveBlueprint(t, a, clk, 120, "done")
}

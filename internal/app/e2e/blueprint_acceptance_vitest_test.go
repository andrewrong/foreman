package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
)

// test:blueprint-acceptance-vitest-no-match-reaches-coder (D-644): the
// acceptance command is `vitest run -t 'adds phantom'` and vitest skips every
// test and exits 0 (the output is a real sample). The check stage fails the
// item, the resumed coder reads why under "Previous failure", and a later run
// that executes a matching test passes. The first coder's context names the
// selected test. vitest itself is a shell function printing the coder's file.
func TestBlueprintAcceptanceVitestNoMatchReachesCoder(t *testing.T) {
	t.Parallel()
	sample := func(name string) string {
		b, err := os.ReadFile("../../spec/model/testdata/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	q := NewScriptQueue(t)
	files := OkFiles()
	files["vt.txt"] = sample("vitest-skipped-color")
	q.Push(api.RoleCoder, CoderCommits("implement Sum", files))
	fix := CoderCommits("add the test", map[string]string{"vt.txt": sample("vitest-matched")})
	fix.NeedFresh = true
	q.Push(api.RoleCoder, fix)
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertAcceptanceCommandReq(t, a, "vitest() { cat vt.txt; }; vitest run -t 'adds phantom'")
	contexts := map[string]string{}
	collect := CollectContexts(f, contexts)
	passed := 0
	for tick := 0; tick < 200 && passed == 0; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		collect()
		Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer'`, &passed)
	}
	if passed == 0 || q.Launches(api.RoleCoder) != 2 {
		t.Fatalf("reviewer runs %d, coder launches %d; want the no-match refused once, then the matching run to reach review", passed, q.Launches(api.RoleCoder))
	}
	var first, second string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &first)
	if got := Sections(contexts[first])["Current step "+ReqID+"/S1"]; !strings.Contains(got, "selects tests: adds phantom; name your tests so this command selects them") {
		t.Errorf("first coder's Current step lacks the selected test name:\n%s", got)
	}
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id) DESC, id DESC LIMIT 1`, &second)
	failure := Sections(contexts[second])["Previous failure"]
	for _, want := range []string{"acceptance-A1", "no test matches -t adds phantom; name your test adds phantom ", "A -t pattern that matches no test passes vacuously."} {
		if !strings.Contains(failure, want) {
			t.Errorf("second coder's Previous failure lacks %q:\n%s", want, failure)
		}
	}
}

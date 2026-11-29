package client

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// With work in several projects, status groups requirements, sessions and
// waiting items under a heading per project (D-100); one project renders as before.
func TestStatusRenderGroupsByProject(t *testing.T) {
	st := fixture()
	st.Requirements = []server.Req{
		{ID: "R-optdesk-3", Priority: "P1", Phase: "building", Title: "t1", LastRun: tnow()},
		{ID: "R-sandbox-1", Priority: "P2", Phase: "building", Title: "t2", LastRun: tnow()},
	}
	st.Sessions = []server.Session{{RunID: "r1", ReqID: "R-sandbox-1", Role: "coder", StartedAt: tnow()}}
	st.Waiting = []server.Wait{{Kind: "hold", ReqID: "R-optdesk-3", Ref: "owner"}}
	got := Render(st, time.UTC)
	i, j := strings.Index(got, "\nproject optdesk\n"), strings.Index(got, "\nproject sandbox\n")
	if i < 0 || j < i {
		t.Fatalf("want a heading per project in name order:\n%s", got)
	}
	optdesk, sandbox := got[i:j], got[j:]
	for _, c := range []struct{ section, want, not string }{
		{optdesk, "R-optdesk-3", "R-sandbox-1"},
		{optdesk, "hold  R-optdesk-3  owner", "r1  coder"},
		{sandbox, "r1  coder", "R-optdesk-3"},
	} {
		if !strings.Contains(c.section, c.want) || strings.Contains(c.section, c.not) {
			t.Errorf("section must hold %q and not %q:\n%s", c.want, c.not, c.section)
		}
	}
	if !strings.Contains(got, "\ncost (USD") || strings.Index(got, "\ncost (USD") < j {
		t.Errorf("cost is global and comes last:\n%s", got)
	}
}

package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// worstCI combines per-workflow answers the way ops.CIWorkflowsState does.
func worstCI(states []string) string {
	rank := map[string]int{"green": 0, "none": 1, "pending": 2, "failed": 3}
	out := "green"
	for _, s := range states {
		if rank[s] > rank[out] {
			out = s
		}
	}
	return out
}

// test:keeper-ci-none-judged-by-ancestor (D-214): a workflow a commit did not
// trigger (its paths filter skipped it, so the forge has no run: "none") is
// judged by the newest commit since the live version that did run it, and
// does not block the deploy forever.
func TestKeeperCiNoneJudgedByAncestor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		midWeb   string // ci-web on the middle commit
		deployed bool
	}{
		"ancestor green":     {"green", true},
		"ancestor failed":    {"failed", false},
		"ancestor pending":   {"pending", false},
		"no ancestor ran it": {"none", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			s := r.service("svc", func(s *services.Service) { s.CIWorkflows = []string{"ci-go", "ci-web"} })
			k, owner := newKeeper(r, s)
			ctx := context.Background()
			r.clk.Advance(20 * 365 * 24 * time.Hour) // every commit is older than the settle time
			poll := func(id string) {
				t.Helper()
				_ = Enqueue(r.home, Request{ID: id, Repo: "acme/app", Files: []string{"main.go"}})
				if err := k.Poll(ctx); err != nil {
					t.Fatal(err)
				}
			}
			live := r.commit("ok")
			poll("live")
			if CurrentSHA(s) != live {
				t.Fatalf("the first commit was not deployed: %q", CurrentSHA(s))
			}
			r.clk.Advance(MinInterval) // the minimum interval between automatic deploys (D-625)
			mid := r.commit("ok", "web/a.txt")
			head := r.commit("ok", "docs/b.txt")
			// ci-go ran on every commit; ci-web only on mid (it is path-filtered).
			owner.set(func() {
				owner.ciBy = func(sha string, wf []string) string {
					var got []string
					for _, w := range wf {
						switch {
						case w == "ci-go":
							got = append(got, "green")
						case sha == mid:
							got = append(got, tc.midWeb)
						default:
							got = append(got, "none")
						}
					}
					return worstCI(got)
				}
			})
			poll("next")
			if tc.deployed {
				if CurrentSHA(s) != head {
					t.Fatalf("not deployed although ci-web was not triggered for the head: current %q", CurrentSHA(s))
				}
				return
			}
			p, ok := readPending(s)
			if CurrentSHA(s) != live || !ok || !strings.Contains(p.Why, "ci-web") || !strings.Contains(p.Why, short(mid)) {
				t.Fatalf("deployed, or the wait is not explained (current %q): %+v", CurrentSHA(s), p)
			}
		})
	}
}

// test:keeper-ci-none-waits-for-young-commit (D-214): a commit younger than the settle time may have no run only because the
// forge has not created it yet: it keeps waiting.
func TestKeeperCiNoneWaitsForYoungCommit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.CIWorkflows = []string{"ci-web"} })
	k, owner := newKeeper(r, s) // the fake clock is before the commits: they are "young"
	ctx := context.Background()
	live := r.commit("ok")
	_ = Enqueue(r.home, Request{ID: "a", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil || CurrentSHA(s) != live {
		t.Fatalf("first deploy: %v, %q", err, CurrentSHA(s))
	}
	owner.set(func() { owner.ci = "none" })
	r.commit("ok", "x.txt")
	_ = Enqueue(r.home, Request{ID: "b", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != live {
		t.Fatalf("deployed a young commit with no CI run: %q", CurrentSHA(s))
	}
}

package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// syncWorkspace records the base syncs and adopts in the log shared with the
// session launches.
type syncWorkspace struct {
	adoptWorkspace
	syncErr error
}

func (w *syncWorkspace) SyncBase(_ context.Context, reqID, repo, branch string) error {
	*w.log = append(*w.log, "sync "+reqID+" "+repo+" "+branch)
	return w.syncErr
}

func syncRoundEnv(t *testing.T, syncErr error) (*Scheduler, *[]string) {
	t.Helper()
	s, log := codeRoundEnv(t, 7, nil)
	p := s.pj("R-p-1")
	p.Workspace = &syncWorkspace{adoptWorkspace: adoptWorkspace{log: log}, syncErr: syncErr}
	return s, log
}

// test:coder-round-syncs-base-before-session (D-413): a coder round starts in a
// session repo that already holds the default branch: the sync comes after the
// adopt of the remote branch (D-333) and before the session launches.
func TestCoderRoundSyncsBaseBeforeSession(t *testing.T) {
	s, log := syncRoundEnv(t, nil)
	runCodeRound(t, s)
	got := strings.Join(*log, "\n")
	want := "adopt R-p-1 /sessions/R-p-1 foreman/R-p-1\nsync R-p-1 /sessions/R-p-1 foreman/R-p-1\nstart /sessions/R-p-1"
	if got != want {
		t.Errorf("order of events:\n%s\nwant:\n%s", got, want)
	}
}

// A failed or conflicting sync does not stop the round, and it is for the start of
// a Run, not for every Tick that watches it.
func TestCoderRoundSyncsBaseOncePerRunAndGoesOnWhenItFails(t *testing.T) {
	s, log := syncRoundEnv(t, errors.New("conflict"))
	runCodeRound(t, s)
	runCodeRound(t, s)
	n, started := 0, false
	for _, e := range *log {
		n += strings.Count(e, "sync ")
		started = started || strings.HasPrefix(e, "start")
	}
	if n != 1 || !started {
		t.Errorf("%d syncs, started=%v: %v", n, started, *log)
	}
}

// test:every-coder-entry-path-syncs-base (D-413): the invariant "a coder session
// starts only in a session repo that holds the default branch" is checked through
// the dispatcher (execute), the one entry every coder start goes through: a first
// run, a fix round (PR row), a held requirement retried as a new Run, and a
// requirement that starts after its prerequisite merged. A path that launched a
// session without the sync would fail its row.
func TestEveryCoderEntryPathSyncsBase(t *testing.T) {
	cases := []struct {
		name  string
		pr    int
		setup string // extra SQL on the requirement before the run
		runs  []string
	}{
		{"first run", 0, "", []string{"run-1"}},
		{"fix round on a pushed branch", 7, "", []string{"run-1", "run-2"}},
		{"handoff retry in the held session repo", 7, `UPDATE requirements SET bp = json_set(COALESCE(bp, '{}'), '$.state', 'handed_off') WHERE id = 'R-p-1'`, []string{"run-9"}},
		{"after prerequisite merged", 0, `UPDATE requirements SET after = '[{"req":"R-p-0","until":"merged"}]' WHERE id = 'R-p-1'`, []string{"run-1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, log := syncRoundEnv(t, nil)
			ctx := context.Background()
			if c.pr == 0 {
				execSQL(t, s, `DELETE FROM pull_requests WHERE req_id = 'R-p-1'`)
			}
			if c.setup != "" {
				execSQL(t, s, c.setup)
			}
			for _, id := range c.runs {
				st, err := s.loadStep(ctx, "R-p-1/S1")
				if err != nil {
					t.Fatal(err)
				}
				req, err := s.loadReq(ctx, "R-p-1")
				if err != nil {
					t.Fatal(err)
				}
				before := len(*log)
				s.execute(ctx, st, req, runRow{ID: id})
				ev := (*log)[before:]
				if sync, start := firstIndex(ev, "sync "), firstIndex(ev, "start"); start < 0 || sync < 0 || sync > start {
					t.Errorf("run %s: sync at %d, session start at %d: %v", id, sync, start, ev)
				}
			}
		})
	}
}

func firstIndex(ev []string, prefix string) int {
	for i, e := range ev {
		if strings.HasPrefix(e, prefix) {
			return i
		}
	}
	return -1
}

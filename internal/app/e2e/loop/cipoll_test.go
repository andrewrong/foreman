package loop

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

const prListRequest = "GET /repos/acme/widgets/pulls"

// pollWatch ticks the daemon every 30 seconds for d (the throttle intervals,
// 60s and 180s, are multiples of it) and returns the instants at which the
// fake GitHub saw a poll round (one PR list each).
func pollWatch(s *Scenario, d time.Duration) []time.Time {
	var at []time.Time
	seen := s.Gh.Count(prListRequest)
	for end := s.Clk.Now().Add(d); s.Clk.Now().Before(end); {
		s.Clk.Advance(29 * time.Second) // Tick adds the 30th second
		s.Tick()
		if n := s.Gh.Count(prListRequest); n > seen {
			at = append(at, s.Clk.Now())
			seen = n
		}
	}
	return at
}

// D-119: an integrate step waiting for CI polls GitHub once a minute, once
// every three minutes after 15 minutes of waiting, and pushes only when the
// requirement branch head is new; a new head brings the interval back to a
// minute. Requests are counted at the fake GitHub, pushes at the remote.
func TestCiWatchPollsAtBoundedInterval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := NewScenario(t)
	s.Gh.Pending = true // L1 never finishes: the step keeps waiting

	// A post-receive hook counts the pushes that update a ref.
	pushLog := filepath.Join(t.TempDir(), "pushes")
	hook := "#!/bin/sh\necho push >> " + pushLog + "\n"
	testkit.WriteFileMode(t, filepath.Join(s.F.Remote, "hooks", "post-receive"), hook, 0o700)
	pushes := func() int {
		raw, _ := os.ReadFile(pushLog)
		return len(raw) / len("push\n")
	}

	// Run until the pull request exists: that tick is a poll round and a PR
	// event, so the schedule below starts from it.
	s.Until(200, "pull request opened", func() bool { return s.Gh.Count("POST /repos/acme/widgets/pulls") > 0 })
	opened := s.Clk.Now()
	if got := s.Gh.Count(prListRequest); got != 1 {
		t.Fatalf("%d poll rounds before the pull request was opened, want 1", got)
	}
	if got := pushes(); got != 1 {
		t.Fatalf("%d pushes up to the pull request, want 1", got)
	}

	// Move the remote branch behind foreman's back: a second push of the same
	// head would put it back, so it staying put proves no push happens.
	branch := "refs/heads/foreman/" + ReqID
	pushed := s.F.RemoteSHA(branch)
	base := s.F.RemoteSHA("refs/heads/main")
	// The probe: the remote branch is behind while the pull request API still
	// shows the pushed head (pinned), so foreman keeps waiting as for a GitHub
	// lag. A remote rewind the pull request shows is a hand-off instead (D-741).
	// This test guards the poll rate and no re-push of an unchanged head; no
	// re-push while the pull request head differs is guarded by
	// TestExternalCommitLostHandedOff.
	headOf := s.Gh.HeadOf
	s.Gh.Set(func() { s.Gh.HeadOf = func(string) string { return pushed } })
	s.F.Must(s.F.Git.Run(ctx, s.F.Remote, "update-ref", branch, base))

	// 20 simulated minutes: 14 polls a minute apart in the first 15 minutes,
	// then every three minutes (the first at opened+17m).
	polls := pollWatch(s, 20*time.Minute)
	var offsets []time.Duration
	for _, p := range polls {
		offsets = append(offsets, p.Sub(opened))
	}
	var want []time.Duration
	for m := 1; m <= 14; m++ {
		want = append(want, time.Duration(m)*time.Minute)
	}
	want = append(want, 17*time.Minute, 20*time.Minute)
	if len(offsets) != len(want) {
		t.Fatalf("polls at %v, want %v", offsets, want)
	}
	for i := range want {
		if offsets[i] != want[i] {
			t.Fatalf("polls at %v, want %v", offsets, want)
		}
	}
	if got := s.F.RemoteSHA(branch); got != base {
		t.Errorf("remote branch is %s: an unchanged head was pushed again", got)
	}
	if got := pushes(); got != 1 {
		t.Errorf("%d pushes in 20 minutes with an unchanged head, want 1 in total", got)
	}
	// One poll round is a bounded handful of requests (list, PR, checks, runs).
	if total := len(s.Gh.Requests); total > 5*s.Gh.Count(prListRequest)+10 {
		t.Errorf("%d requests for %d poll rounds", total, s.Gh.Count(prListRequest))
	}

	// A new head: pushed once, and the poll interval is a minute again.
	head, err := s.App.Integ.BranchSHA(ctx, ReqID)
	if err != nil {
		t.Fatal(err)
	}
	if pushed != head {
		t.Fatalf("fixture: pushed %s, branch %s", pushed, head)
	}
	line := func(args ...string) string {
		out, err := s.F.Git.Line(ctx, s.App.Integ.Path, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	tree := line("rev-parse", head+"^{tree}")
	// The gate passes only commits by foreman or a session (D-708).
	next, err := s.F.Git.WithIdentity(wsgit.Identity{Name: "foreman", Email: "foreman@users.noreply.example"}).Line(ctx, s.App.Integ.Path, "commit-tree", tree, "-p", head, "-m", "new head")
	if err != nil {
		t.Fatal(err)
	}
	s.F.Must(s.F.Git.Run(ctx, s.App.Integ.Path, "update-ref", "refs/heads/foreman/"+ReqID, next, head))
	s.Gh.Set(func() { s.Gh.HeadOf = headOf }) // the probe is over
	s.Tick()                                  // the push is not throttled
	if got := s.F.RemoteSHA(branch); got != next {
		t.Fatalf("remote branch is %s after the new head, want %s", got, next)
	}
	if got := pushes(); got != 2 {
		t.Errorf("%d pushes after the new head, want 2 in total", got)
	}
	polls = pollWatch(s, 6*time.Minute)
	for i := 1; i < len(polls); i++ { // the first may follow the push at once
		if gap := polls[i].Sub(polls[i-1]); gap != time.Minute {
			t.Errorf("poll gap after a new head is %v, want 1m (polls %v)", gap, polls)
		}
	}
	if len(polls) < 5 {
		t.Errorf("%d polls in 6 minutes after a new head, want at least 5", len(polls))
	}
	if got := pushes(); got != 2 {
		t.Errorf("%d pushes after the new head settled, want 2 in total", got)
	}
}

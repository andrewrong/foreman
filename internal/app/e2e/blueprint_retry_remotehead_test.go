package e2e

import (
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:e2e-retry-compares-remote-head (D-318): the hand-off's recorded head is
// a merge commit that exists on the remote while the session repository's
// branch lags; the owner's retry with no push is B101 (a new repair round,
// repair_rounds 1), not B97 (repair_rounds stays at the cap and only the check
// reruns), and the retry round reaches done.
func TestE2eRetryComparesRemoteHead(t *testing.T) {
	t.Parallel()
	if got := RetryAfterRemoteMerge(t, false); got != "1" {
		t.Errorf("repair_rounds %s after a retry on the unchanged remote head, want 1 (B101)", got)
	}
}

// A commit the owner pushed after the hand-off is still B97 (checking, rounds at cap).
func TestE2eRetryMovedRemoteHeadChecks(t *testing.T) {
	t.Parallel()
	if got := RetryAfterRemoteMerge(t, true); got != "2" {
		t.Errorf("repair_rounds %s after a retry on a pushed head, want 2 (B97)", got)
	}
}

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// A restarting daemon waits for the previous foremand to release the home
// lock, proceeds once it does, fails at once with a zero wait, and fails with
// the usual message when the wait runs out.
func TestDaemonWaitsForLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	start := time.Unix(1_700_000_000, 0)

	// held opens the home's stores as the "old foremand".
	held := func(t *testing.T) (string, *Stores) {
		home := t.TempDir()
		old, err := Open(ctx, home, clock.NewFake(start))
		if err != nil {
			t.Fatal(err)
		}
		return home, old
	}
	type result struct {
		s   *Stores
		err error
	}
	run := func(home string, clk clock.Clock, w LockWait) <-chan result {
		done := make(chan result, 1)
		go func() { s, err := OpenWait(ctx, home, clk, w); done <- result{s, err} }()
		return done
	}

	t.Run("waits then proceeds", func(t *testing.T) {
		home, old := held(t)
		clk := newTimerClock(start)
		var logs []string
		cfg := LockWait{Max: time.Minute,
			Logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}
		done := run(home, clk, cfg)
		<-clk.armed // first failed attempt
		clk.Advance(DefaultLockPoll)
		<-clk.armed // second failed attempt: still waiting
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		clk.Advance(DefaultLockPoll)
		r := <-done
		if r.err != nil {
			t.Fatalf("openStores after release: %v", r.err)
		}
		defer r.s.Close()
		if len(logs) != 1 || !strings.Contains(logs[0], "waiting up to 1m0s") || !strings.Contains(logs[0], fmt.Sprintf("pid %d", os.Getpid())) {
			t.Errorf("logs = %q, want one waiting line naming the holder pid", logs)
		}
		// The new holder excludes everyone else again.
		if _, err := Open(ctx, home, clk); !errors.Is(err, ErrLocked) {
			t.Errorf("third Open = %v, want ErrLocked", err)
		}
	})

	t.Run("zero wait fails at once", func(t *testing.T) {
		home, old := held(t)
		defer old.Close()
		_, err := Open(ctx, home, clock.NewFake(start))
		if !errors.Is(err, ErrLocked) {
			t.Fatalf("err = %v, want ErrLocked", err)
		}
	})

	t.Run("expiry fails with the usual message", func(t *testing.T) {
		home, old := held(t)
		defer old.Close()
		clk := newTimerClock(start)
		done := run(home, clk, LockWait{Max: 2 * time.Second})
		for {
			select {
			case r := <-done:
				if !errors.Is(r.err, ErrLocked) || !strings.Contains(r.err.Error(), "directory is locked by another foremand") {
					t.Fatalf("err = %v, want ErrLocked message", r.err)
				}
				if got := clk.Now().Sub(start); got != 2*time.Second {
					t.Errorf("gave up after %v, want 2s", got)
				}
				return
			case <-clk.armed:
				clk.Advance(DefaultLockPoll)
			}
		}
	})
}

// timerClock is a fake clock that reports every timer it arms, so a test can
// tell the code under test is waiting before it advances time.
type timerClock struct {
	*clock.Fake
	armed chan struct{}
}

func newTimerClock(start time.Time) *timerClock {
	return &timerClock{Fake: clock.NewFake(start), armed: make(chan struct{}, 1000)}
}

func (c *timerClock) NewTimer(d time.Duration) clock.Timer {
	t := c.Fake.NewTimer(d)
	c.armed <- struct{}{}
	return t
}

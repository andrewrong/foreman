package ship

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gofrs/flock"

	"github.com/andrewrong/foreman/internal/clock"
)

// Holder says who holds the global ship lock; it is written next to the lock
// file as JSON so a waiter can name the holder (D-344).
type Holder struct {
	Session string    `json:"session"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
}

func holderPath(lock string) string { return lock + ".holder" }

func readHolder(lock string) (Holder, bool) {
	var h Holder
	b, err := os.ReadFile(holderPath(lock))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return Holder{}, false
	}
	return h, true
}

// pidAlive reports whether a process with that id exists.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// lockReport throttles the waiter's message: once per holder, then once a minute.
const lockReport = time.Minute

// AcquireLock takes the global ship lock, waiting for it on clk (poll apart)
// while it is held. The waiter says who holds it and for how long. The kernel
// drops a flock when its process dies, so a holder that was killed is simply
// replaced; its leftover holder file is reported as stale. The returned func
// releases the lock.
func AcquireLock(ctx context.Context, path string, me Holder, clk clock.Clock, poll time.Duration, say func(string, ...any)) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	l := flock.New(path)
	var lastHolder Holder
	var lastSaid time.Time
	for {
		ok, err := l.TryLock()
		if err != nil {
			return nil, err
		}
		if ok {
			break
		}
		h, known := readHolder(path)
		if now := clk.Now(); lastSaid.IsZero() || h != lastHolder || now.Sub(lastSaid) >= lockReport {
			lastHolder, lastSaid = h, now
			if known {
				say("waiting for the ship lock: held by %s (pid %d) for %s", h.Session, h.PID, now.Sub(h.Started).Round(time.Second))
			} else {
				say("waiting for the ship lock: held by another ship")
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-clk.After(poll):
		}
	}
	if old, ok := readHolder(path); ok {
		say("took over a stale ship lock from %s (pid %d, started %s): that ship is gone", old.Session, old.PID, old.Started.Format(time.RFC3339))
	}
	b, _ := json.Marshal(me)
	if err := os.WriteFile(holderPath(path), b, 0o644); err != nil {
		_ = l.Unlock()
		return nil, fmt.Errorf("write lock holder: %w", err)
	}
	var once bool
	return func() {
		if once {
			return
		}
		once = true
		_ = os.Remove(holderPath(path)) // before the unlock: never delete the next holder's file
		_ = l.Unlock()
	}, nil
}

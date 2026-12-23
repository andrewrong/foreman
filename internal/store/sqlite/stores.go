package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/migrate"
)

// ErrLocked means another process (or Stores) already owns the directory.
var ErrLocked = errors.New("sqlite: directory is locked by another foremand")

// LockFile is the name of the exclusive lock file inside the store directory.
const LockFile = "foremand.lock"

// Stores holds the three databases under one directory plus the exclusive
// directory lock that enforces a single foremand writer.
type Stores struct {
	Global, Work, CI *DB
	lock             *os.File
}

// LockWait bounds how long OpenWait retries a held directory lock.
type LockWait struct {
	// Max is the longest wait; zero fails at once with ErrLocked.
	Max time.Duration
	// Poll is the pause between attempts; zero means DefaultLockPoll.
	Poll time.Duration
	// Logf, if set, is told once that the lock is being waited for, naming
	// the holder's pid when the lock file records one.
	Logf func(format string, args ...any)
}

// DefaultLockPoll is the pause between lock attempts.
const DefaultLockPoll = 500 * time.Millisecond

// Open takes an exclusive non-blocking flock on dir/foremand.lock (failing
// fast with ErrLocked), then opens and migrates global.db, work.db and ci.db.
func Open(ctx context.Context, dir string, clk clock.Clock) (*Stores, error) {
	return OpenWait(ctx, dir, clk, LockWait{})
}

// OpenWait is Open that retries a held lock for up to w.Max on clk, then
// fails with ErrLocked as Open does. The holder records its pid in the lock
// file once it owns the lock. Exclusivity is unchanged: the flock is the only
// thing that grants the directory.
func OpenWait(ctx context.Context, dir string, clk clock.Clock, w LockWait) (*Stores, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	poll := w.Poll
	if poll <= 0 {
		poll = DefaultLockPoll
	}
	deadline := clk.Now().Add(w.Max)
	var lf *os.File
	logged := false
	for {
		f, err := os.OpenFile(filepath.Join(dir, LockFile), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			lf = f
			break
		}
		holder := readHolder(f)
		_ = f.Close()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		left := deadline.Sub(clk.Now())
		if left <= 0 {
			return nil, fmt.Errorf("%w: %s", ErrLocked, dir)
		}
		t := clk.NewTimer(min(poll, left))
		if w.Logf != nil && !logged {
			logged = true
			who := ""
			if holder > 0 {
				who = fmt.Sprintf(" (pid %d)", holder)
			}
			w.Logf("waiting up to %s for another foremand%s to release %s", w.Max, who, LockFile)
		}
		select {
		case <-t.C():
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
	}
	_ = lf.Truncate(0)
	_, _ = lf.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	if err := seedFromTemplate(dir); err != nil {
		_ = lf.Close()
		return nil, err
	}
	s := &Stores{lock: lf}
	for _, e := range []struct {
		dst  **DB
		name string
	}{{&s.Global, migrate.Global}, {&s.Work, migrate.Work}, {&s.CI, migrate.CI}} {
		db, err := openDB(ctx, filepath.Join(dir, e.name+".db"), e.name, clk)
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		*e.dst = db
	}
	return s, nil
}

// Close closes all databases and releases the directory lock.
func (s *Stores) Close() error {
	var first error
	for _, d := range []*DB{s.Global, s.Work, s.CI} {
		if d == nil {
			continue
		}
		if err := d.Close(); err != nil && first == nil {
			first = err
		}
	}
	if s.lock != nil {
		_ = syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
		_ = s.lock.Close()
		s.lock = nil
	}
	return first
}

// readHolder returns the pid recorded in the lock file, or 0.
func readHolder(f *os.File) int {
	b := make([]byte, 32)
	n, _ := f.ReadAt(b, 0)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b[:n])))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

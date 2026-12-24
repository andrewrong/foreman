package shorttmp

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// GoCacheLockName is the lock file inside a Go build cache directory (D-599).
// Every process foreman starts that uses the cache holds a shared flock on it
// for its whole life; whoever deletes cache entries must first get the
// exclusive lock, so it never trims under a live user.
const GoCacheLockName = ".foreman-inuse.lock"

// ErrGoCacheInUse is returned by TrimGoCache when a process holds the shared
// in-use lock: nothing was deleted.
var ErrGoCacheInUse = errors.New("go build cache is in use")

func openLock(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, GoCacheLockName), os.O_CREATE|os.O_RDWR, 0o600)
}

// LockGoCacheShared opens the in-use lock of the cache at dir and takes the
// shared lock on it. The lock lives as long as the returned file (or any
// duplicate of it, such as a child's inherited copy) stays open.
func LockGoCacheShared(dir string) (*os.File, error) {
	f, err := openLock(dir)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// lockGoCacheExclusive takes the exclusive lock without waiting; busy reports
// that someone holds a shared one.
func lockGoCacheExclusive(dir string) (f *os.File, busy bool, err error) {
	f, err = openLock(dir)
	if err != nil {
		return nil, false, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.Is(err, unix.EWOULDBLOCK), err
	}
	return f, false, nil
}

// goCacheOf is the GOCACHE of cmd's environment (the last setting wins; the
// process environment when cmd.Env is nil), "" when it is unset, "off" or not
// an absolute path.
func goCacheOf(cmd *exec.Cmd) string {
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	dir := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GOCACHE="); ok {
			dir = v
		}
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return dir
}

// ShareGoCache makes cmd, once started, hold the shared in-use lock of its
// GOCACHE: the lock file is passed as an extra file, so the kernel drops the
// lock when the child (and anything it leaves running) exits, however it dies.
// Call it after cmd.Env is final and before Start; the returned release closes
// the launcher's own copy and may be called after Start (or instead of it).
// A cache that cannot be locked is logged and the command still runs: a build
// must not fail for its bookkeeping.
func ShareGoCache(cmd *exec.Cmd) (release func()) {
	dir := goCacheOf(cmd)
	if dir == "" {
		return func() {}
	}
	f, err := LockGoCacheShared(dir)
	if err != nil {
		slog.Warn("go cache in-use lock unavailable; a cache trim may run under this command", "dir", dir, "err", err)
		return func() {}
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, f)
	return func() { f.Close() }
}

// HoldExclusiveExit is the exit status of RunHold --exclusive when the cache is
// in use and the command did not run (EX_TEMPFAIL).
const HoldExclusiveExit = 75

// RunHold serves "foreman gocache hold [--exclusive] -- <cmd...>": it runs cmd
// with the caller's streams and environment while holding the shared in-use
// lock of $GOCACHE, and returns cmd's exit status (2 for bad usage, 127 when it
// cannot start). With --exclusive it is for a deleter: cmd runs only when the
// exclusive lock is free (no user), holding it meanwhile; otherwise it exits
// HoldExclusiveExit without running cmd.
func RunHold(args []string, stdout, stderr io.Writer) int {
	exclusive := len(args) > 0 && args[0] == "--exclusive"
	if exclusive {
		args = args[1:]
	}
	if len(args) < 2 || args[0] != "--" {
		fmt.Fprintln(stderr, "usage: foreman gocache hold [--exclusive] -- <command> [args...]")
		return 2
	}
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	if exclusive {
		dir := goCacheOf(cmd)
		if dir == "" {
			fmt.Fprintln(stderr, "foreman gocache hold: GOCACHE is not an absolute path")
			return 2
		}
		f, busy, err := lockGoCacheExclusive(dir)
		if busy {
			fmt.Fprintf(stderr, "foreman gocache hold: %s is in use; not running the command\n", dir)
			return HoldExclusiveExit
		} else if err != nil {
			fmt.Fprintf(stderr, "foreman gocache hold: %v\n", err)
			return 1
		}
		defer f.Close()
	} else {
		defer ShareGoCache(cmd)()
	}
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintf(stderr, "foreman gocache hold: %v\n", err)
		return 127
	}
	return 0
}

// GoCacheSkipWarn is how long the sweep may find the cache in use, tick after
// tick, before it warns that the cache is over its cap and cannot be trimmed
// (D-599): longer than a ship run, so a normal busy spell stays quiet.
const GoCacheSkipWarn = 3 * time.Hour

// GoCacheBytes is the bytes the entries of the cache at dir take, as TrimGoCache
// counts them (0 when there is none).
func GoCacheBytes(dir string) int64 {
	subs, _ := os.ReadDir(dir)
	var n int64
	for _, sub := range subs {
		if sub.IsDir() && cacheSubdir.MatchString(sub.Name()) {
			for _, e := range cacheFiles(filepath.Join(dir, sub.Name())) {
				n += e.size
			}
		}
	}
	return n
}

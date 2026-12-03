package launch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// D-178: master/warm is a symbolic link to the live version directory
// master/v-<id>. A warm-up builds a new version and repoints the link with one
// atomic rename; a Run leases the version it resolved with a shared flock on
// master/.leases/<version> that it holds until it ends, and a version is removed
// only by a process that gets LOCK_EX|LOCK_NB on that file, so nothing a Run
// reads ever changes under it. The lease files sit beside, not inside, the
// versions: a version is readable by sessions, and a session that could open
// its lease file could lock it exclusively and block every launch. A detached
// session inherits the lock descriptor (cmd.ExtraFiles survives exec), so the
// lease also outlives a foremand restart and ends with the last process holding
// the descriptor.
const (
	versionPrefix = "v-"
	leasesDirName = ".leases"
	// A lock is taken without blocking, tried leaseTries times leaseWait apart:
	// removers hold it exclusively only for a rename.
	leaseTries = 10
	leaseWait  = 20 * time.Millisecond
)

// openLeaseFile opens (creating) the lease file of version name.
func openLeaseFile(master, name string) (*os.File, error) {
	dir := filepath.Join(master, leasesDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
}

// lockLease takes the lock how on f without blocking, retrying a bounded number
// of times.
func lockLease(f *os.File, how int) error {
	var err error
	for i := range leaseTries {
		if i > 0 {
			time.Sleep(leaseWait) // real-clock: flock polling on an OS lock; no fake clock can release it
		}
		if err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != syscall.EWOULDBLOCK {
			return err
		}
	}
	return err
}

// ErrNoWarm is returned by LeaseWarm when the project has no warm cache.
var ErrNoWarm = errors.New("launch: no warm cache")

// Lease is a shared lock on one warm version.
type Lease struct {
	Name string // version directory name below the master
	Dir  string // master/Name
	f    *os.File
	// master is kept so Close can try to remove a version that is no longer live.
	master string
}

// File is the lock descriptor, for cmd.ExtraFiles of a detached session.
func (l *Lease) File() *os.File { return l.f }

// Close releases the lease and removes its version when it is no longer the
// live one and nobody else holds it.
func (l *Lease) Close() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Close() // closing the descriptor drops the lock
	l.f = nil
	removeVersion(l.master, l.Name)
}

// ensureVersioned turns a plain master/warm directory (what earlier foreman
// versions built) into version v-0 behind the warm symlink, in place: nothing
// is rebuilt or copied.
func ensureVersioned(master string) error {
	live := filepath.Join(master, warmDirName)
	fi, err := os.Lstat(live)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return err
	}
	unlock, err := flock(filepath.Join(master, swapLockName), syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer unlock()
	if fi, err = os.Lstat(live); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return err // another process migrated it first
	}
	name := versionPrefix + "0"
	if err := os.Rename(live, filepath.Join(master, name)); err != nil {
		return err
	}
	return os.Symlink(name, live)
}

// LiveVersion returns the version directory name warm points to.
func LiveVersion(master string) (string, error) {
	name, err := os.Readlink(filepath.Join(master, warmDirName))
	if err != nil {
		return "", err
	}
	if filepath.Base(name) != name || !strings.HasPrefix(name, versionPrefix) {
		return "", fmt.Errorf("launch: warm points to %q, not a version directory", name)
	}
	return name, nil
}

// LeaseWarm takes a shared lease on the live warm version of master. It
// returns ErrNoWarm when there is none.
func LeaseWarm(master string) (*Lease, error) {
	if err := ensureVersioned(master); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoWarm
		}
		return nil, err
	}
	var last error
	for range 5 { // a version removed between the readlink and the lock: look again
		name, err := LiveVersion(master)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, ErrNoWarm
			}
			return nil, err
		}
		l, err := LeaseVersion(master, name)
		if err == nil {
			return l, nil
		}
		last = err
	}
	return nil, last
}

// validVersionName: a plain v-<id> name, never a path.
func validVersionName(name string) bool {
	return name != "" && filepath.Base(name) == name && strings.HasPrefix(name, versionPrefix) && name != versionPrefix
}

// LeaseVersion leases the named version, live or not (a retried Run keeps the
// version its private caches link into).
func LeaseVersion(master, name string) (*Lease, error) {
	if !validVersionName(name) {
		return nil, fmt.Errorf("launch: %q is not a warm version name", name)
	}
	dir := filepath.Join(master, name)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("launch: warm version %s is not a directory", name)
	}
	f, err := openLeaseFile(master, name)
	if err != nil {
		return nil, err
	}
	if err := lockLease(f, syscall.LOCK_SH); err != nil {
		f.Close()
		return nil, err
	}
	// A remover holds LOCK_EX until its rename is done: once we hold the lock,
	// the directory is either still there for good or gone.
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		f.Close()
		return nil, fmt.Errorf("launch: warm version %s was removed", name)
	}
	return &Lease{Name: name, Dir: dir, f: f, master: master}, nil
}

// removeVersion deletes version name unless it is live or leased.
func removeVersion(master, name string) {
	if live, err := LiveVersion(master); err != nil || live == name {
		return
	}
	dir := filepath.Join(master, name)
	f, err := openLeaseFile(master, name)
	if err != nil {
		return
	}
	if lockLease(f, syscall.LOCK_EX) != nil {
		f.Close()
		return // a Run (or a detached session) still holds it
	}
	dead := filepath.Join(master, ".dead-"+name)
	renamed := os.Rename(dir, dead) == nil
	if renamed {
		_ = os.Remove(filepath.Join(master, leasesDirName, name))
	}
	f.Close() // a launch waiting for the lock now finds the directory gone
	if renamed {
		removeAllWritable(dead)
	}
}

// pruneVersions removes every version that is neither live nor leased.
func pruneVersions(master string) {
	entries, err := os.ReadDir(master)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), versionPrefix) {
			removeVersion(master, e.Name())
		}
	}
	// Lease files of versions that are gone (a launch that raced a removal).
	if ls, err := os.ReadDir(filepath.Join(master, leasesDirName)); err == nil {
		for _, e := range ls {
			if !isDir(filepath.Join(master, e.Name())) {
				_ = os.Remove(filepath.Join(master, leasesDirName, e.Name()))
			}
		}
	}
}

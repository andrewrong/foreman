package launch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// D-178: master/warm is a symbolic link to the live version directory
// master/v-<id>. A warm-up builds a new version and repoints the link with one
// atomic rename; a Run leases the version it resolved with a shared flock on
// <version>/.lease that it holds until it ends, and a version is removed only
// by a process that gets LOCK_EX|LOCK_NB on that file, so nothing a Run reads
// ever changes under it. A detached session inherits the lock descriptor
// (cmd.ExtraFiles survives exec), so the lease also outlives a foremand
// restart and ends with the last process holding the descriptor.
const (
	versionPrefix = "v-"
	leaseName     = ".lease"
)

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
	path := filepath.Join(dir, leaseName)
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		f.Close()
		return nil, err
	}
	// A remover holds LOCK_EX while it deletes: when it let go, the file we
	// opened may be gone. The lease is good only if the path still names it.
	a, errA := f.Stat()
	b, errB := os.Stat(path)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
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
	f, err := os.OpenFile(filepath.Join(dir, leaseName), os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return // a Run (or a detached session) still holds it
	}
	dead := filepath.Join(master, ".dead-"+name)
	if os.Rename(dir, dead) == nil {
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
}

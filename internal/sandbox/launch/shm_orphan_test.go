//go:build darwin || linux

package launch

import (
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// test:shm-orphan-sweep-removes-only-dead-pg-segments (D-355 1): a segment with
// nobody attached, a dead creator and the 56 bytes of Postgres's SysV segment is
// removed even though it existed before the command; nothing else is.
func TestShmOrphanSweepRemovesOnlyDeadPgSegments(t *testing.T) {
	f := &fakeShm{lists: [][]ShmSeg{{
		{ID: 1, Size: 56}, // orphan of an earlier run
		{ID: 2, Nattch: 3, Size: 56, CreatorAlive: true}, // production Postgres
		{ID: 3, Size: 56, CreatorAlive: true},            // postmaster still starting
		{ID: 4, Nattch: 1, Size: 56},                     // attached
		{ID: 5, Size: 4096},                              // another program's segment
		{ID: 6, Size: 56},                                // second orphan
	}}}
	Launcher{PassThrough: true, Shm: f}.BeginCleanup(policy.Policy{})
	if want := []int{1, 6}; !slices.Equal(f.removed, want) {
		t.Errorf("removed %v before the command, want exactly %v", f.removed, want)
	}
}

// ownSegments restricts the real table to the segments this test process
// created and lets them look orphaned, so no other segment of the host is touched.
type ownSegments struct{ ShmTable }

func (o ownSegments) List() ([]ShmSeg, error) {
	segs, err := o.ShmTable.List()
	segs = slices.DeleteFunc(segs, func(s ShmSeg) bool { return s.Cpid != os.Getpid() })
	for i := range segs {
		segs[i].CreatorAlive = false
	}
	return segs, err
}

// test:real-shm-orphan-sweep-by-size (D-355 1): against the real kernel the size
// is read right: the 56-byte segment goes, the other one stays.
func TestRealShmOrphanSweepBySize(t *testing.T) {
	get := func(size int) int {
		id, err := unix.SysvShmGet(unix.IPC_PRIVATE, size, unix.IPC_CREAT|0o600)
		if err != nil {
			t.Skipf("cannot create a SysV segment here: %v", err)
		}
		t.Cleanup(func() { _, _ = unix.SysvShmCtl(id, unix.IPC_RMID, nil) })
		return id
	}
	orphan, other := get(56), get(4096)
	if _, err := RealShm().List(); err != nil {
		t.Skipf("cannot list SysV segments here: %v", err)
	}
	Launcher{PassThrough: true, Shm: ownSegments{RealShm()}}.BeginCleanup(policy.Policy{})
	if _, err := unix.SysvShmCtl(orphan, unix.IPC_STAT, &unix.SysvShmDesc{}); err == nil {
		t.Error("the 56-byte orphan still exists after the sweep")
	}
	if _, err := unix.SysvShmCtl(other, unix.IPC_STAT, &unix.SysvShmDesc{}); err != nil {
		t.Errorf("the segment of another size was removed: %v", err)
	}
}

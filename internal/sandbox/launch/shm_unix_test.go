//go:build darwin || linux

package launch

import (
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// creatorGone makes the test process's own segments look orphaned: the real
// creator of a leaked segment is a dead postmaster, here the test is the creator.
type creatorGone struct{ ShmTable }

func (c creatorGone) List() ([]ShmSeg, error) {
	segs, err := c.ShmTable.List()
	for i := range segs {
		if segs[i].Cpid == os.Getpid() {
			segs[i].CreatorAlive = false
		}
	}
	return segs, err
}

// D-325 against the real kernel: a segment created after the snapshot with
// nobody attached is listed, seen as detached and removed; one that existed
// before the snapshot survives.
func TestRealShmSweepRemovesNewSegmentKeepsOld(t *testing.T) {
	old, err := unix.SysvShmGet(unix.IPC_PRIVATE, 4096, unix.IPC_CREAT|0o600)
	if err != nil {
		t.Skipf("cannot create a SysV segment here: %v", err)
	}
	defer unix.SysvShmCtl(old, unix.IPC_RMID, nil)
	tbl := creatorGone{RealShm()}
	base, err := SnapshotShm(tbl)
	if err != nil {
		t.Skipf("cannot list SysV segments here: %v", err)
	}
	fresh, err := unix.SysvShmGet(unix.IPC_PRIVATE, 4096, unix.IPC_CREAT|0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.SysvShmCtl(fresh, unix.IPC_RMID, nil)
	got, err := SweepShm(tbl, base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, fresh) || slices.Contains(got, old) {
		t.Fatalf("swept %v; want %d (new) and not %d (old)", got, fresh, old)
	}
	if _, err := unix.SysvShmCtl(old, unix.IPC_STAT, &unix.SysvShmDesc{}); err != nil {
		t.Errorf("pre-existing segment was removed: %v", err)
	}
	if _, err := unix.SysvShmCtl(fresh, unix.IPC_STAT, &unix.SysvShmDesc{}); err == nil {
		t.Error("new segment still exists after the sweep")
	}
}

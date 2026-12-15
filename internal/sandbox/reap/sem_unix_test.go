//go:build darwin || linux

package reap

import (
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// ownSets restricts the real table to the sets this test created and reports no
// Postgres, so no other set of the host (a live database) is touched.
type ownSets struct {
	SemTable
	ids []int
}

func (o ownSets) List() ([]SemSet, error) {
	sets, err := o.SemTable.List()
	return slices.DeleteFunc(sets, func(s SemSet) bool { return !slices.Contains(o.ids, s.ID) }), err
}
func (o ownSets) PgRunning() (bool, error) { return false, nil }

// test:real-sem-sweep-by-size (D-447 1): against the real kernel the 17-semaphore
// set goes and the other one stays.
func TestRealSemSweepBySize(t *testing.T) {
	get := func(n int) int {
		out, err := exec.Command("perl", "-e", `use IPC::SysV qw(IPC_PRIVATE IPC_CREAT); my $i = semget(IPC_PRIVATE, $ARGV[0], IPC_CREAT|0600); print defined $i ? $i : "err $!"`, strconv.Itoa(n)).Output()
		id, aerr := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil || aerr != nil {
			t.Skipf("cannot create a SysV semaphore set here: %v %q", err, out)
		}
		t.Cleanup(func() { _ = exec.Command("ipcrm", "-s", strconv.Itoa(id)).Run() })
		return id
	}
	orphan, other := get(17), get(3)
	tbl := ownSets{RealSem(), []int{orphan, other}}
	if sets, err := tbl.List(); err != nil || len(sets) != 2 {
		t.Skipf("cannot list SysV semaphores here: %v %v", sets, err)
	}
	got, err := SweepSem(tbl)
	if err != nil || !slices.Equal(got, []int{orphan}) {
		t.Fatalf("swept %v err %v, want only %d", got, err, orphan)
	}
	sets, _ := tbl.List()
	if len(sets) != 1 || sets[0].ID != other {
		t.Errorf("sets left %v, want only the 3-semaphore set %d", sets, other)
	}
}

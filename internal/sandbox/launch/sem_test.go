package launch

import (
	"github.com/andrewrong/foreman/internal/sandbox/reap"
	"slices"
	"strings"
	"testing"
)

type fakeSem struct {
	sets    []reap.SemSet
	pg      bool
	removed []int
}

func (f *fakeSem) List() ([]reap.SemSet, error) {
	return slices.DeleteFunc(slices.Clone(f.sets), func(s reap.SemSet) bool { return slices.Contains(f.removed, s.ID) }), nil
}
func (f *fakeSem) PgRunning() (bool, error) { return f.pg, nil }
func (f *fakeSem) Remove(id int) error      { f.removed = append(f.removed, id); return nil }

// test:sem-sweep-removes-orphan-pg-sets (D-447 1): with no Postgres of the user
// running, the 17-semaphore sets are removed, before the command (an earlier
// run's leak) and in the cleanup line; other sizes are not. With a Postgres
// alive nothing is removed, so a production database on the same uid is safe.
func TestSemSweepRemovesOrphanPgSets(t *testing.T) {
	sets := []reap.SemSet{{ID: 1, Nsems: 17}, {ID: 2, Nsems: 3}, {ID: 3, Nsems: 17}}
	idle := &fakeSem{sets: sets}
	line := func(f *fakeSem) string {
		c := Launcher{PassThrough: true, Shm: &fakeShm{lists: [][]ShmSeg{{}}}, Sem: f}.BeginCleanup(newPolicy(t))
		return c.End()
	}
	if got := line(idle); !slices.Equal(idle.removed, []int{1, 3}) || !strings.Contains(got, "removed 2 orphan SysV semaphore set(s) [1 3]") {
		t.Errorf("removed %v, log %q; want 1 and 3 and a cleanup line", idle.removed, got)
	}
	busy := &fakeSem{sets: sets, pg: true}
	if got := line(busy); len(busy.removed) != 0 || got != "" {
		t.Errorf("a Postgres is alive: removed %v, log %q; want nothing", busy.removed, got)
	}
}

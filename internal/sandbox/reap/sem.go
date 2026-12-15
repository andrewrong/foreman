package reap

import "slices"

// SemSet is one SysV semaphore set owned by the current user.
type SemSet struct {
	ID    int
	Nsems int
}

// SemTable is the kernel's SysV semaphore table, injectable for tests.
type SemTable interface {
	// List returns the current user's sets.
	List() ([]SemSet, error)
	// PgRunning reports whether a postgres process of the current user is alive.
	// The kernel names no owner process for a set, so this is the only sign that
	// a set may still be in use (a production Postgres on the same uid).
	PgRunning() (bool, error)
	// Remove deletes a set (IPC_RMID).
	Remove(id int) error
}

// pgSemSetSize is the size of a Postgres semaphore set: 16 semaphores plus the
// magic one (PGSemaphoreCreate).
const pgSemSetSize = 17

// SweepSem removes the current user's Postgres-sized semaphore sets while no
// Postgres of the user runs: nothing can then be using them, whether they were
// left by this command or by an earlier run or crash (D-447). Any live postgres
// process keeps every set, since the kernel cannot say whose a set is. It
// returns the ids removed (sorted) and the first error.
func SweepSem(t SemTable) ([]int, error) {
	sets, err := t.List()
	if err != nil {
		return nil, err
	}
	sets = slices.DeleteFunc(sets, func(s SemSet) bool { return s.Nsems != pgSemSetSize })
	if len(sets) == 0 {
		return nil, nil
	}
	if live, err := t.PgRunning(); err != nil || live {
		return nil, err
	}
	var removed []int
	var first error
	for _, s := range sets {
		if err := t.Remove(s.ID); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		removed = append(removed, s.ID)
	}
	slices.Sort(removed)
	return removed, first
}

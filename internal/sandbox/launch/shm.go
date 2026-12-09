package launch

import "slices"

// ShmSeg is one SysV shared memory segment owned by the current user.
type ShmSeg struct {
	ID           int
	Nattch       int // processes attached right now
	Cpid         int // creator pid
	Size         int // bytes
	CreatorAlive bool
}

// ShmTable is the kernel's SysV shared memory table, injectable for tests.
type ShmTable interface {
	// List returns the current user's segments.
	List() ([]ShmSeg, error)
	// Remove marks a segment for removal (IPC_RMID).
	Remove(id int) error
}

// pgShmSize is the size of the small SysV segment Postgres creates to guard its
// data directory.
const pgShmSize = 56

// SweepShm removes the segments that are not in base (created since), have no
// attached process and whose creator process is gone: what a killed Postgres
// leaves. Segments of the baseline and attached or still-starting ones are
// never touched. It returns the ids removed (sorted).
func SweepShm(t ShmTable, base []ShmSeg) ([]int, error) {
	segs, err := t.List()
	if err != nil {
		return nil, err
	}
	return removeShm(t, segs, func(s ShmSeg) bool {
		return !slices.ContainsFunc(base, func(b ShmSeg) bool { return b.ID == s.ID })
	})
}

// removeShm removes the segments that match and are dead: nobody attached and
// the creator gone. It returns the ids removed (sorted) and the first error.
func removeShm(t ShmTable, segs []ShmSeg, match func(ShmSeg) bool) ([]int, error) {
	var removed []int
	var first error
	for _, s := range segs {
		if s.Nattch != 0 || s.CreatorAlive || !match(s) {
			continue
		}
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

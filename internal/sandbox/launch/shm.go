package launch

import "slices"

// ShmSeg is one SysV shared memory segment owned by the current user.
type ShmSeg struct {
	ID           int
	Nattch       int // processes attached right now
	Cpid         int // creator pid
	CreatorAlive bool
}

// ShmTable is the kernel's SysV shared memory table, injectable for tests.
type ShmTable interface {
	// List returns the current user's segments.
	List() ([]ShmSeg, error)
	// Remove marks a segment for removal (IPC_RMID).
	Remove(id int) error
}

// ShmBaseline is the set of segment ids that existed before a command ran.
type ShmBaseline map[int]struct{}

// SnapshotShm records the segments that exist now (D-325).
func SnapshotShm(t ShmTable) (ShmBaseline, error) {
	segs, err := t.List()
	if err != nil {
		return nil, err
	}
	b := ShmBaseline{}
	for _, s := range segs {
		b[s.ID] = struct{}{}
	}
	return b, nil
}

// SweepShm removes the segments that are not in base (created since), have no
// attached process and whose creator process is gone: what a killed Postgres
// leaves. Segments of the baseline and attached or still-starting ones are
// never touched. It returns the ids removed (sorted).
func SweepShm(t ShmTable, base ShmBaseline) ([]int, error) {
	segs, err := t.List()
	if err != nil {
		return nil, err
	}
	var removed []int
	var first error
	for _, s := range segs {
		if _, old := base[s.ID]; old || s.Nattch != 0 || s.CreatorAlive {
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

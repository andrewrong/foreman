package launch

import (
	"slices"
	"testing"
)

type fakeShm struct {
	lists   [][]ShmSeg // successive List results
	n       int
	removed []int
}

func (f *fakeShm) List() ([]ShmSeg, error) {
	i := min(f.n, len(f.lists)-1)
	f.n++
	return f.lists[i], nil
}
func (f *fakeShm) Remove(id int) error { f.removed = append(f.removed, id); return nil }

// D-325: only segments created since the baseline, detached and whose creator
// is gone, are removed; earlier ones and attached ones never are.
func TestShmSweepRemovesOnlyNewDetachedOrphans(t *testing.T) {
	before := ShmSeg{ID: 1, Nattch: 0}                   // existed before the run: leaked earlier, not ours to touch
	prod := ShmSeg{ID: 2, Nattch: 3, CreatorAlive: true} // the production Postgres
	f := &fakeShm{lists: [][]ShmSeg{
		{before, prod},
		{before, prod,
			{ID: 10, Nattch: 0},                     // orphan of this run
			{ID: 11, Nattch: 2},                     // still attached
			{ID: 12, Nattch: 0, CreatorAlive: true}, // creator still starting up
			{ID: 13, Nattch: 0},                     // second orphan
		},
	}}
	base, err := SnapshotShm(f)
	if err != nil {
		t.Fatal(err)
	}
	got, err := SweepShm(f, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{10, 13}; !slices.Equal(got, want) || !slices.Equal(f.removed, want) {
		t.Errorf("swept %v, removed %v; want exactly %v", got, f.removed, want)
	}
}

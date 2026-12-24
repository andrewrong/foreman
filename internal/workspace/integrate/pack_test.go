package integrate

import (
	"fmt"
	"path/filepath"
	"testing"
)

func integPacks(w *world) int {
	ps, _ := filepath.Glob(filepath.Join(w.integ.Path, ".git", "objects", "pack", "*.pack"))
	return len(ps)
}

// TestIntegrateDirRepacksPastThreshold: every FetchFromSession keeps a pack
// (fetch.fsckObjects), so the long-lived integration directory is repacked
// once it holds more than its limit, without copying the mirror's objects.
func TestIntegrateDirRepacksPastThreshold(t *testing.T) {
	w := newWorld(t, "main")
	w.integ.UsePackLimit(3)
	var last string
	for i := 0; i < 7; i++ {
		w.commitOnBranch("foreman/r1", "main", map[string]string{fmt.Sprintf("f%d.txt", i): "x"}, fmt.Sprintf("c%d", i))
		last = w.fetchStep("foreman/r1", fmt.Sprintf("s%d", i))
		if n := integPacks(w); n > 3 {
			t.Fatalf("after fetch %d the integration dir holds %d packs, want at most 3", i, n)
		}
	}
	w.integLine("cat-file", "-e", last+"^{commit}")
	w.integLine("fsck", "--full", "--no-dangling")
}

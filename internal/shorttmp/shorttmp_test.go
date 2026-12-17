package shorttmp

import (
	"testing"
	"time"
)

// test:short-tmp-budget (task short-ram-root): the root limit follows from the
// 32-byte TMPDIR limit and the longest name (worked example: /fm-<8 B>-<6 hex>
// takes 19 bytes).
func TestShortTmpBudget(t *testing.T) {
	if MaxRootLen != 13 {
		t.Errorf("MaxRootLen = %d, want 13", MaxRootLen)
	}
	if got := len("/mnt/ramdisk/fm-n1abcde3-0a1b2c"); got > MaxLen {
		t.Errorf("a name of the longest run id under /mnt/ramdisk is %d bytes, over %d", got, MaxLen)
	}
}

// The noter's session id names its sandbox TMPDIR, so it never exceeds
// MaxRunIDLen however many sessions the daemon has run, and consecutive ids
// differ. test:noter-run-id-fits-short-tmp
func TestNoterRunIdFitsShortTmp(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	seen := map[string]bool{}
	for seq := int64(1); seq <= 500; seq++ {
		id := NoterRunID(now, seq)
		if len(id) > MaxRunIDLen {
			t.Fatalf("seq %d: id %q is %d bytes, limit %d", seq, id, len(id), MaxRunIDLen)
		}
		if seq <= 36 {
			if seen[id] {
				t.Fatalf("seq %d: id %q repeats within one second", seq, id)
			}
			seen[id] = true
		}
	}
}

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

// test:short-test-root (D-514): a test that needs a short path picks the
// configured tmp_root, so its scratch files go where the RAM disk is, and
// falls back to /tmp when the root is unset or gone.
func TestShortTestRoot(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(RootEnv, dir)
	if got := TestRoot(); got != dir {
		t.Errorf("TestRoot() = %q, want the root %q", got, dir)
	}
	t.Setenv(RootEnv, dir+"/missing")
	if got := TestRoot(); got != "/tmp" {
		t.Errorf("a missing root: TestRoot() = %q, want /tmp", got)
	}
	t.Setenv(RootEnv, "")
	if got := TestRoot(); got != "/tmp" {
		t.Errorf("no root: TestRoot() = %q, want /tmp", got)
	}
}

package shorttmp

import (
	"fmt"
	"os"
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
	t.Setenv(RamRootEnv, "")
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

// test:short-test-root-ram-root (D-529): without an exported tmp_root a test
// still follows RAM_ROOT (the single RAM-disk setting of ram.env) when that is
// an existing directory short enough for socket paths; a missing, too long or
// unset RAM_ROOT falls back to /tmp, and ScratchRoot is "" (the system temp
// dir) instead of /tmp so non-socket scratch keeps the user's own TMPDIR.
func TestShortTestRootRamRoot(t *testing.T) {
	short := mkShort(t)
	t.Setenv(RootEnv, "")
	t.Setenv(RamRootEnv, short)
	if got := TestRoot(); got != short {
		t.Errorf("RAM_ROOT set: TestRoot() = %q, want %q", got, short)
	}
	if got := ScratchRoot(); got != short {
		t.Errorf("RAM_ROOT set: ScratchRoot() = %q, want %q", got, short)
	}
	other := t.TempDir()
	t.Setenv(RootEnv, other)
	if got := TestRoot(); got != other {
		t.Errorf("both set: TestRoot() = %q, want FOREMAN_TMP_ROOT %q", got, other)
	}
	t.Setenv(RootEnv, "")
	t.Setenv(RamRootEnv, short+"/missing")
	if got := TestRoot(); got != "/tmp" {
		t.Errorf("unmounted RAM_ROOT: TestRoot() = %q, want /tmp", got)
	}
	if got := ScratchRoot(); got != "" {
		t.Errorf("unmounted RAM_ROOT: ScratchRoot() = %q, want empty", got)
	}
	long := t.TempDir() // an existing directory, longer than MaxRootLen
	if len(long) <= MaxRootLen {
		t.Fatalf("test dir %q is not longer than %d", long, MaxRootLen)
	}
	t.Setenv(RamRootEnv, long)
	if got := TestRoot(); got != "/tmp" {
		t.Errorf("long RAM_ROOT: TestRoot() = %q, want /tmp", got)
	}
}

// mkShort makes a short existing directory outside any configured root.
func mkShort(t *testing.T) string {
	t.Helper()
	d := fmt.Sprintf("/tmp/rr%d", os.Getpid())
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

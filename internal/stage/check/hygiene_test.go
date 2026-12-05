package check

import (
	"strings"
	"testing"
)

// test:admission-s2-classifies-l0-failure-with-hint (D-323 2): the failing
// output of the baseline L0, as the health record keeps it, is classified per
// failing test into H1 (write outside TMPDIR / the sandbox), H2 (network) and
// H3 (fixed port), each with the fixed hint and the first matching test; a
// real assertion failure is none of them, a passing run is OK.
func TestAdmissionS2ClassifiesL0FailureWithHint(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestLock (0.01s)\n" +
		"    pg_test.go:21: open /tmp/.s.PGSQL.5432.lock: operation not permitted\n" +
		"FAIL\nFAIL\texample.test/pg\t0.02s\n" +
		"--- FAIL: TestListen (0.00s)\n" +
		"    srv_test.go:9: listen tcp :8080: bind: address already in use\n" +
		"--- FAIL: TestFetch (0.00s)\n" +
		"    srv_test.go:19: dial tcp: lookup example.org: no such host\n" +
		"--- FAIL: TestSum (0.00s)\n" +
		"    sum_test.go:9: Sum(1, 2) != 3\n" +
		"FAIL\nFAIL\texample.test/srv\t0.03s\n"
	h := ClassifyHygiene(log, false)
	if !h.Known || h.OK || len(h.Items) != 3 {
		t.Fatalf("verdict %+v, want 3 classified items", h)
	}
	want := []struct{ class, pkg, test string }{
		{"H1", "example.test/pg", "TestLock"},
		{"H3", "example.test/srv", "TestListen"},
		{"H2", "example.test/srv", "TestFetch"},
	}
	for i, w := range want {
		it := h.Items[i]
		if it.Class != w.class || it.Pkg != w.pkg || it.Test != w.test || it.Hint == "" {
			t.Errorf("item %d = %+v, want %+v with a hint", i, it, w)
		}
	}
	if !strings.Contains(h.Items[0].Hint, "TMPDIR") || !strings.Contains(h.Items[1].Hint, "port") {
		t.Errorf("hints %q / %q do not name the fix", h.Items[0].Hint, h.Items[1].Hint)
	}
	if h := ClassifyHygiene("--- FAIL: TestSum (0.00s)\n    sum_test.go:9: got 3 want 4\nFAIL\nFAIL\texample.test/a\t0.1s\n", false); !h.Known || h.OK || len(h.Items) != 0 {
		t.Errorf("assertion failure classified: %+v", h)
	}
	if h := ClassifyHygiene("", true); !h.Known || !h.OK {
		t.Errorf("passing run: %+v", h)
	}
}

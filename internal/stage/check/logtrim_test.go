package check

import (
	"fmt"
	"strings"
	"testing"
)

// D-102 ③: a long go test log keeps the "running tests" lines at its head and
// the failure at its tail, inside the limits.
func TestLogTailKeepsHeadAndTail(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("$ go test ./...\npanic: test timed out after 10m0s\n\trunning tests:\n\t\tTestHang (10m0s)\n\n")
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "goroutine %d [running]: %s\n", i, strings.Repeat("x", 60))
	}
	b.WriteString("FAIL\texample.test/sum\t600.1s\n")
	got := logTail(b.String())
	if len(got) > MaxLogBytes || strings.Count(got, "\n")+1 > MaxLogLines {
		t.Errorf("log is %d bytes, %d lines", len(got), strings.Count(got, "\n")+1)
	}
	for _, want := range []string{"running tests:", "TestHang (10m0s)", logMarker, "FAIL\texample.test/sum"} {
		if !strings.Contains(got, want) {
			t.Errorf("trimmed log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "goroutine 100 ") {
		t.Errorf("middle of the log kept")
	}
}

func TestLogTailKeepsHeadAndTailOfHugeLines(t *testing.T) {
	t.Parallel()
	got := logTail("HEAD" + strings.Repeat("é", 9000) + strings.Repeat("ü", 9000) + "TAIL\n")
	if len(got) > MaxLogBytes || !strings.HasPrefix(got, "HEAD") || !strings.HasSuffix(got, "TAIL") {
		t.Errorf("len %d, head %q, tail %q", len(got), got[:8], got[len(got)-8:])
	}
}

func TestLogTailShortLogUnchanged(t *testing.T) {
	t.Parallel()
	in := "$ go test\nok\n"
	if got := logTail(in); got != "$ go test\nok" {
		t.Errorf("got %q", got)
	}
}

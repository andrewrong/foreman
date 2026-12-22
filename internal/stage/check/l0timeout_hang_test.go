package check

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// hangingL0 runs one L0 command that prints out and then blocks on a fifo until
// l0_budget.timeout (120s on a fake clock) kills it, and returns the check's event.
func hangingL0(t *testing.T, out string) model.Event {
	t.Helper()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ready, gate, outFile := filepath.Join(w.root, "ready"), filepath.Join(w.root, "gate"), filepath.Join(w.root, "out.log")
	for _, f := range []string{ready, gate} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(outFile, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := clock.NewFake(time.Unix(1_800_000_000, 0))
	w.env.L0Timeout, w.env.Clock = 120*time.Second, fake
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "cat " + outFile + "; echo up > " + ready + "; read x < " + gate}}
	done := make(chan model.Event, 1)
	go func() {
		ev, err := Run(context.Background(), w.env, req)
		if err != nil {
			t.Error(err)
		}
		done <- ev
	}()
	f, err := os.Open(ready)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(f).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	f.Close()
	fake.Advance(120 * time.Second)
	return <-done
}

// test:l0-timeout-test-hang-is-code-failure (D-579): an L0 command killed at
// l0_budget.timeout whose own output shows the project's tests failed, were
// cancelled or timed out is the change's failure: check_fail, and the coder's
// log tail names the failing test. The sample is the node test runner's log of
// requirement R-pi-agent-lab-77 (a test that timed out after 20000ms left the
// process alive until the L0 limit); the filler pushes it past the log limits.
func TestL0TimeoutTestHangIsCodeFailure(t *testing.T) {
	t.Parallel()
	sample, err := os.ReadFile(filepath.Join("testdata", "node_test_hang.txt"))
	if err != nil {
		t.Fatal(err)
	}
	filler := strings.Repeat("✔ an earlier passing test (0.2ms)\n", 300)
	for _, tc := range []struct {
		name, out string
		want      []string
	}{
		{"node runner", filler + string(sample), []string{
			"✖ starting the saved-content runtime renames long notes", "test timed out after 20000ms", "ℹ cancelled 2", "timed out after 2m0s"}},
		{"go test", "=== RUN   TestSlow\npanic: test timed out after 10m0s\nrunning tests:\n\tTestSlow (10m0s)\n", []string{
			"panic: test timed out after 10m0s", "TestSlow (10m0s)", "timed out after 2m0s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ev := hangingL0(t, tc.out)
			if ev.Name != model.EventCheckFail {
				t.Fatalf("event %s (%q), want check_fail: a test hang is the code's failure, not infra", ev.Name, ev.Detail)
			}
			for _, w := range tc.want {
				if !strings.Contains(ev.LogTail, w) {
					t.Errorf("coder-facing log tail lacks %q:\n%s", w, ev.LogTail)
				}
			}
		})
	}
}

// A timeout whose output shows no test failure (a silent hang, a hang while
// installing) stays infra with the l0_timeout detail (D-195).
func TestL0TimeoutWithoutTestEvidenceStaysInfra(t *testing.T) {
	t.Parallel()
	ev := hangingL0(t, "npm warn deprecated left-pad@1.0.0\nadded 312 packages in 41s\n✔ one passing test (1ms)\nℹ cancelled 0\n")
	if ev.Name != model.EventInfra || !strings.Contains(ev.Detail, "timed out after 2m0s (l0_budget.timeout)") {
		t.Fatalf("event %s (%q), want infra l0 timeout", ev.Name, ev.Detail)
	}
}

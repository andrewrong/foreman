package check

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// The check stage's L0 commands run at low priority like sessions and the
// health check do, so builds and tests do not take the machine from the owner.
func TestCheckStageRunsL0AtLowPriority(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	out, err := exec.Command("/usr/bin/nice").Output()
	if err != nil {
		t.Skipf("nice not usable: %v", err)
	}
	base, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	want := min(base+10, 19)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "nice; exit 1"}} // prints its niceness, then fails to bring the log back
	ev, err := Run(context.Background(), w.env, req)
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v err %v, want check_fail carrying the log", ev, err)
	}
	if !slices.Contains(strings.Split(ev.LogTail, "\n"), strconv.Itoa(want)) {
		t.Errorf("log %q does not show niceness %d", ev.LogTail, want)
	}
}

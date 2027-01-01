package privreview

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/testkit"
)

// hang makes the fake privguard, for /src/beta, leave a child that holds the
// pipe "gate" open for as long as it lives, and wait for that child.
func (r *rig) hang() string {
	r.t.Helper()
	gate := filepath.Join(r.dir, "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		r.t.Fatal(err)
	}
	testkit.WriteFileMode(r.t, r.cfg.Program, `#!/bin/sh
d=$(dirname "$0")
for last; do :; done
if [ "$(basename "$last")" = beta ]; then
  (exec 3>"$d/gate"; echo ready >&3; exec sleep 600) &
  wait
fi
cat "$d/alpha.out"
exit 1
`, 0o700)
	r.answer("alpha", "1", "x@1111111:1: other: r [0a0a0a0a]\nprivguard review: not finished: big.bin is too large to read; look at it yourself\n")
	return gate
}

// stopIn ticks, waits until beta hangs, calls stop and returns once the tick is
// over and no child of privguard is left.
func (r *rig) stopIn(ctx context.Context, gate string, stop func()) {
	r.t.Helper()
	var wg sync.WaitGroup
	r.daily.Tick(ctx, r.cfg, "/foreman-home", r.db, r.clk, &wg, Owner{Limit: r.limit, Log: func(string) {},
		Note: func(_ context.Context, s string) error {
			r.notes = append(r.notes, s)
			return nil
		}})
	f, err := os.Open(gate)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	in := bufio.NewReader(f)
	if _, err := in.ReadString('\n'); err != nil {
		r.t.Fatal(err)
	}
	stop()
	wg.Wait()
	_, _ = io.Copy(io.Discard, in) // ends only when the grandchild is gone
}

// restarted runs the next attempt in a new daemon whose privguard is clean.
func (r *rig) restarted() {
	testkit.WriteFileMode(r.t, r.cfg.Program, "#!/bin/sh\necho \"$*\" >> \"$(dirname \"$0\")/calls\"\n", 0o700)
	r.daily = &Daily{}
	r.clk.Advance(time.Hour)
	r.tick()
}

func TestPrivacyReviewStopKeepsWhatWasRead(t *testing.T) {
	r := newRig(t, morning(10, 0))
	gate := r.hang()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.stopIn(ctx, gate, cancel)
	want(t, r.status(), "未完成", "发现 1 处", "1 处未读全")
	r.restarted()
	calls := r.calls()
	if len(calls) != 1 || !strings.HasSuffix(calls[0], "/src/beta") {
		t.Errorf("only beta was left to read: %v", calls)
	}
	want(t, r.status(), "失败", "发现 1 处", "1 处未读全", "beta：复查被中断")
	if len(r.notes) != 1 {
		t.Fatalf("notes = %v", r.notes)
	}
	want(t, r.notes[0], "x@1111111:1", "alpha big.bin", "beta：复查被中断")
}

func TestPrivacyReviewAttemptLimitIsInterrupted(t *testing.T) {
	r := newRig(t, morning(10, 0))
	gate := r.hang()
	limit, expire := context.WithCancel(context.Background())
	r.daily.bound = func(context.Context) (context.Context, context.CancelFunc) { return limit, expire }
	r.stopIn(context.Background(), gate, expire)
	want(t, r.status(), "未完成", "beta：复查被中断")
	r.restarted()
	want(t, r.status(), "失败", "beta：复查被中断", "发现 1 处")
	if n := strings.Count(r.status(), "复查被中断"); n != 1 {
		t.Errorf("%d interruption lines: %s", n, r.status())
	}
}

// test:privacy-review-status-says-running (D-723): a review that is still
// running is said to be, and since when; one that stopped or failed stays
// unfinished, with its reason.
func TestPrivacyReviewStatusSaysRunning(t *testing.T) {
	r := newRig(t, morning(10, 0))
	gate := r.hang()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var during string
	r.stopIn(ctx, gate, func() {
		r.clk.Advance(20 * time.Minute)
		during = r.status()
		cancel()
	})
	want(t, during, "2026-12-28 10:00 开始，正在运行（第 1/3 次）")
	if strings.Contains(during, "未完成") {
		t.Errorf("a running review is called unfinished: %s", during)
	}
	want(t, r.status(), "未完成（第 1/3 次），将重试", "beta：复查被中断")

	r = newRig(t, morning(10, 0))
	r.answer("alpha", "4", "")
	r.tick()
	want(t, r.status(), "未完成（第 1/3 次），将重试", "；alpha：")
}

func TestPrivacyReviewRemovedRepositoryStaysFailed(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.answer("alpha", "4", "")
	r.tick()
	testkit.WriteFile(t, filepath.Join(r.cfg.Home, "config.toml"), strings.Replace(repos, `name = "alpha"`, `name = "renamed"`, 1))
	r.clk.Advance(time.Hour)
	r.tick()
	want(t, r.status(), "失败", "alpha：没有读完", "已从登记中移除")
	if len(r.notes) != 1 || !strings.Contains(r.notes[0], "alpha") {
		t.Errorf("notes = %v", r.notes)
	}
}

func TestPrivacyReviewFailureCarriesNoPathOrConfigText(t *testing.T) {
	for name, c := range map[string]struct {
		setup  func(*rig)
		wantIn string
	}{
		"broken registry": {func(r *rig) {
			testkit.WriteFile(t, filepath.Join(r.cfg.Home, "config.toml"), "version = 1\nkey = \"MATCHEDTEXT\n")
		}, "第 2 行"},
		"no registry": {func(r *rig) { _ = os.Remove(filepath.Join(r.cfg.Home, "config.toml")) }, "读不了 privguard 的登记"},
		"no program":  {func(r *rig) { r.cfg.Program = filepath.Join(r.dir, "absent") }, "无法运行 privguard"},
	} {
		r := newRig(t, morning(10, 0))
		c.setup(r)
		r.tick()
		if len(r.notes) != 1 {
			t.Fatalf("%s: notes = %v", name, r.notes)
		}
		for _, s := range []string{r.status(), r.notes[0]} {
			want(t, s, c.wantIn)
			for _, secret := range []string{"MATCHEDTEXT", r.cfg.Home, r.dir} {
				if strings.Contains(s, secret) {
					t.Errorf("%s: %q carries %q", name, s, secret)
				}
			}
		}
	}
}

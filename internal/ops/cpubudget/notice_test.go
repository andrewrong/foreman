package cpubudget

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// test:cpu-budget-wait-is-announced (D-604): a request that has to wait says so
// once, repeats every 10 minutes while it keeps waiting, and says when it got
// its slots after a long wait. A request served at once prints nothing.
func TestCpuBudgetWaitIsAnnounced(t *testing.T) {
	b, fk, _ := newBudget(t, 10, 0) // budget 10 - 4 = 6
	var out bytes.Buffer
	b.Notice = &out
	four, err := b.Acquire(context.Background(), 4)
	if err != nil {
		t.Fatal(err)
	}
	two, err := b.Acquire(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("a request served at once printed %q", out.String())
	}
	// step advances the clock under the waiter and returns what it printed.
	step := func(d time.Duration) string {
		out.Reset()
		fk.AdvanceWhenBlocked(1, d)
		fk.BlockUntil(1)
		return out.String()
	}

	waiter := acquireAsync(b, 4)
	fk.BlockUntil(1)
	wantNotice(t, out.String(), "等待 CPU 槽", "需要 4 个", "已占用 6 个", "10 分钟后降为 2 个")
	if got := step(Poll); got != "" {
		t.Errorf("repeated on the next poll: %q", got)
	}
	wantNotice(t, step(MaxWait), "仍在等待 CPU 槽", "需要 2 个", "已等 10m")
	if got := step(Poll); got != "" {
		t.Errorf("repeated before another 10 minutes: %q", got)
	}
	wantNotice(t, step(MaxWait), "仍在等待 CPU 槽", "已等 20m")

	out.Reset()
	two.Release()
	four.Release()
	fk.AdvanceWhenBlocked(1, Poll)
	r := <-waiter
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.l.Release()
	wantNotice(t, out.String(), "拿到 2 个 CPU 槽", "等了 20m")
}

// test:cpu-budget-queued-wait-names-the-queue (D-604): a request behind others
// says how many are ahead; a wait of a few seconds ends without a second line.
func TestCpuBudgetQueuedWaitNamesTheQueue(t *testing.T) {
	b, fk, _ := newBudget(t, 6, 0) // budget 2
	held, err := b.Acquire(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	var first, second bytes.Buffer
	b1, b2 := &Budget{Dir: b.Dir, Clock: fk, Load: b.Load, Cores: b.Cores, Notice: &first},
		&Budget{Dir: b.Dir, Clock: fk, Load: b.Load, Cores: b.Cores, Notice: &second}
	w1 := acquireAsync(b1, 2)
	fk.BlockUntil(1)
	fk.Advance(time.Nanosecond) // the second ticket sorts after the first
	w2 := acquireAsync(b2, 2)
	fk.BlockUntil(2)
	wantNotice(t, second.String(), "需要 2 个", "前面还有 1 个请求")
	if strings.Contains(second.String(), "降为") {
		t.Errorf("a medium request never settles for less: %q", second.String())
	}
	held.Release()
	fk.AdvanceWhenBlocked(2, Poll)
	r := <-w1
	if r.err != nil {
		t.Fatal(r.err)
	}
	fk.BlockUntil(1) // the second request is waiting again
	r.l.Release()
	fk.AdvanceWhenBlocked(1, Poll)
	if r = <-w2; r.err != nil {
		t.Fatal(r.err)
	}
	r.l.Release()
	if strings.Contains(first.String()+second.String(), "拿到") {
		t.Errorf("a short wait announced its end: %q %q", first.String(), second.String())
	}
}

func wantNotice(t *testing.T, got string, parts ...string) {
	t.Helper()
	if strings.Count(got, "\n") != 1 {
		t.Errorf("want one line, got %q", got)
	}
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("notice %q lacks %q", got, p)
		}
	}
}

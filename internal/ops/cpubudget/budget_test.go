package cpubudget

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// newBudget is a machine with `cores` cores and `load` 1-minute load, a fake
// clock and a private slot directory. The default reserve is 4 cores.
func newBudget(t *testing.T, cores int, load float64) (*Budget, *clock.Fake, *atomic.Uint64) {
	t.Helper()
	fk := clock.NewFake(time.Unix(1_800_000_000, 0))
	var l atomic.Uint64
	l.Store(uint64(load))
	return &Budget{Dir: t.TempDir(), Clock: fk,
		Load:  func() float64 { return float64(l.Load()) },
		Cores: func() int { return cores }}, fk, &l
}

// test:cpu-budget-request-above-ceiling-settles (D-604): a request larger than the
// most the machine can ever give (cores minus reserve, never below the floor)
// does not wait for the 10 minutes of MaxWait: it gets the ceiling at once.
func TestCpuBudgetRequestAboveCeilingSettles(t *testing.T) {
	b, _, _ := newBudget(t, 4, 0) // ceiling: max(floor 2, 4-4)
	l := func() *Lease {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // one look, no waiting
		l, err := b.Acquire(ctx, 4)
		if err != nil {
			t.Fatalf("a heavy request on a 4-core machine waits: %v", err)
		}
		return l
	}()
	defer l.Release()
	if len(l.files) != 2 {
		t.Errorf("granted %d slots, want the ceiling of 2", len(l.files))
	}
}

// test:ship-gate-cpu-budget-switch (D-604): FOREMAN_CPU_OFF drops the ship gates' budget.
func TestShipGateCpuBudgetSwitch(t *testing.T) {
	on := func(off string) bool { t.Setenv("FOREMAN_CPU_OFF", off); return ForGates(clock.Real()) != nil }
	if !on("") || on("1") {
		t.Error("budget must be set unless FOREMAN_CPU_OFF is set")
	}
}

// canTake reports whether n slots can be had right now: one look, no waiting.
func canTake(b *Budget, n int) bool {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l, err := b.Acquire(ctx, n)
	if err != nil {
		return false
	}
	l.Release()
	return true
}

type result struct {
	l   *Lease
	err error
}

func acquireAsync(b *Budget, n int) <-chan result {
	c := make(chan result, 1)
	go func() {
		l, err := b.Acquire(context.Background(), n)
		c <- result{l, err}
	}()
	return c
}

func pending(c <-chan result) bool {
	select {
	case <-c:
		return false
	default:
		return true
	}
}

// test:cpu-budget-is-cores-minus-reserve (D-604): the budget is computed from the
// machine: cores minus the owner's reserve, so what is granted never exceeds it,
// a request that does not fit waits on the clock, and gets its slots when the
// holders release them.
func TestCpuBudgetIsCoresMinusReserve(t *testing.T) {
	b, fk, _ := newBudget(t, 10, 0) // budget 10 - 4 = 6
	four, err := b.Acquire(context.Background(), 4)
	if err != nil {
		t.Fatal(err)
	}
	two, err := b.Acquire(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if canTake(b, 1) {
		t.Fatal("a slot beyond the budget of 6 was handed out")
	}
	waiter := acquireAsync(b, 2)
	fk.BlockUntil(1) // queued before the release, or it is served without waiting
	two.Release()
	fk.AdvanceWhenBlocked(1, Poll)
	r := <-waiter
	if r.err != nil {
		t.Fatal(r.err)
	}
	if canTake(b, 1) {
		t.Error("the waiter's 2 and the holder's 4 fill the budget, but one more was handed out")
	}
	r.l.Release()
	four.Release()
	if !canTake(b, 6) {
		t.Error("after every release the whole budget is free again")
	}
}

// test:cpu-budget-shrinks-with-foreign-load (D-604): load that is not ours (the
// 1-minute load average minus the slots we hold) shrinks the budget, never below
// the floor; light runs always start.
func TestCpuBudgetShrinksWithForeignLoad(t *testing.T) {
	b, _, load := newBudget(t, 12, 0) // budget 8
	if !canTake(b, 8) {
		t.Fatal("an idle machine should give 8 slots")
	}
	load.Store(5) // budget 12-4-5 = 3
	if canTake(b, 4) || !canTake(b, 3) {
		t.Error("foreign load of 5 should leave a budget of 3")
	}
	held, err := b.Acquire(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	load.Store(7) // 7 total, 2 of them ours: foreign 5, budget 3, 2 held
	if !canTake(b, 1) || canTake(b, 2) {
		t.Error("our own held slots must not count as foreign load")
	}
	held.Release()
	load.Store(60) // floor
	if !canTake(b, 2) || canTake(b, 3) {
		t.Error("the budget is floored at 2")
	}
	l, err := b.Acquire(context.Background(), 0) // light
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
}

// test:cpu-budget-fifo-and-heavy-fallback (D-604): waiting requests are served in
// arrival order (a later small one does not jump a waiting heavy one), and a heavy
// request that waited MaxWait starts with MediumSlots.
func TestCpuBudgetFifoAndHeavyFallback(t *testing.T) {
	b, fk, _ := newBudget(t, 8, 0) // budget 4
	holder, err := b.Acquire(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	heavy := acquireAsync(b, 4)
	fk.BlockUntil(1)
	medium := acquireAsync(b, 2) // fits now, but the heavy one is ahead
	fk.AdvanceWhenBlocked(2, Poll)
	fk.BlockUntil(2)
	if !pending(medium) {
		t.Fatal("a later request jumped the queue")
	}
	holder.Release()
	fk.AdvanceWhenBlocked(2, Poll)
	h := <-heavy
	if h.err != nil {
		t.Fatal(h.err)
	}
	if canTake(b, 1) {
		t.Error("the heavy request should hold all 4 slots")
	}
	if !pending(medium) {
		t.Fatal("the medium request ran while the heavy one held the budget")
	}
	fk.BlockUntil(1) // the medium request is waiting again
	h.l.Release()
	fk.AdvanceWhenBlocked(1, Poll)
	if m := <-medium; m.err != nil {
		t.Fatal(m.err)
	} else {
		m.l.Release()
	}

	// A heavy request that cannot get 4 slots for MaxWait settles for 2.
	b2, fk2, _ := newBudget(t, 8, 0)
	one, err := b2.Acquire(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Release()
	late := acquireAsync(b2, 4)
	fk2.AdvanceWhenBlocked(1, MaxWait+Poll)
	r := <-late
	if r.err != nil {
		t.Fatalf("heavy request did not fall back: %v", r.err)
	}
	if len(r.l.files) != 2 {
		t.Errorf("fallback took %d slots, want 2", len(r.l.files))
	}
}

// test:cpu-budget-wait-ends-on-cancel (D-604): a queued request returns an error
// when its context is canceled and leaves nothing behind in the queue or slots.
func TestCpuBudgetWaitEndsOnCancel(t *testing.T) {
	b, fk, _ := newBudget(t, 10, 0)
	all, err := b.Acquire(context.Background(), 6)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := b.Acquire(ctx, 1); done <- err }()
	fk.BlockUntil(1)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("canceled wait returned no error")
	}
	all.Release()
	if !canTake(b, 6) {
		t.Error("the canceled request still holds slots or a queue place")
	}
}

func fifo(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// test:cpu-budget-run-holds-slots-under-nice (D-604): a command started through
// the budget runs under nice with GOMAXPROCS set to its slot count, holds its
// slots for as long as it lives and frees them when it ends.
func TestCpuBudgetRunHoldsSlotsUnderNice(t *testing.T) {
	b, _, _ := newBudget(t, 10, 0)
	up, gate := fifo(t), fifo(t)
	var out bytes.Buffer
	baseNice := niceOfShell(t)
	cmd := exec.Command("sh", "-c", "echo $GOMAXPROCS $(ps -o ni= -p $$); echo up >"+up+"; cat "+gate+" >/dev/null")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Stdout = &out
	job, err := b.Prepare(context.Background(), cmd, Heavy)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	job.Release() // the launcher's own copy; the child keeps the slots
	if _, err := exec.Command("cat", up).Output(); err != nil {
		t.Fatal(err)
	}
	if canTake(b, 3) || !canTake(b, 2) {
		t.Error("a heavy command should hold 4 of the 6 slots while it runs")
	}
	if err := exec.Command("sh", "-c", ": >"+gate).Run(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(out.String()); len(got) != 2 || got[0] != "4" || got[1] != strconv.Itoa(min(baseNice+10, 20)) {
		t.Errorf("GOMAXPROCS and nice = %v, want [4 base+10]", got)
	}
	if !canTake(b, 6) {
		t.Error("slots still held after the command ended")
	}
}

// test:cpu-budget-classifies-by-recorded-time (D-604): the weight of a go command
// comes from the wall and CPU time recorded for its packages the last time they
// ran: unknown or several packages are medium, a quick single package is light
// (no slots, still nice), a slow one is heavy; the whole module, e2e and -tags pg
// are heavy; an explicit weight overrides. The granted slots become GOMAXPROCS and
// go test -p = min(slots, packages).
func TestCpuBudgetClassifiesByRecordedTime(t *testing.T) {
	b, fk, _ := newBudget(t, 10, 0)
	prep := func(w Weight, args ...string) (*exec.Cmd, *Job) {
		t.Helper()
		cmd := exec.Command("go", args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		job, err := b.Prepare(context.Background(), cmd, w)
		if err != nil {
			t.Fatal(err)
		}
		return cmd, job
	}
	slots := func(job *Job) int { return len(job.lease.files) }
	record := func(pkg string, wall time.Duration) {
		t.Helper()
		cmd := exec.Command("true")
		j := &Job{b: b, lease: &Lease{}, start: fk.Now(), pkgs: []string{pkg}, test: true, cmd: cmd}
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		fk.Advance(wall) // sync-advance: nothing waits, this only dates the job
		j.Done()
	}

	_, j := prep(Auto, "test", "./internal/q")
	if slots(j) != 2 {
		t.Errorf("unknown package: %d slots, want 2 (medium)", slots(j))
	}
	j.Release()

	record("./internal/q", 3*time.Second)
	record("./internal/slow", 90*time.Second)

	cmd, j := prep(Auto, "test", "./internal/q")
	if slots(j) != 0 {
		t.Errorf("quick package: %d slots, want 0 (light)", slots(j))
	}
	if i := slices.Index(cmd.Args, "-p"); i < 0 || cmd.Args[i+1] != "1" {
		t.Errorf("light single package should get -p 1: %v", cmd.Args)
	}
	if !slices.Contains(cmd.Env, "GOMAXPROCS=2") {
		t.Errorf("light command lacks GOMAXPROCS: %v", cmd.Env)
	}
	j.Release()

	cmd, j = prep(Auto, "test", "./internal/slow")
	if slots(j) != 4 || !slices.Contains(cmd.Env, "GOMAXPROCS=4") {
		t.Errorf("slow package: %d slots env %v, want 4", slots(j), cmd.Env)
	}
	j.Release()

	cmd, j = prep(Auto, "test", "./internal/q", "./internal/r")
	if slots(j) != 2 {
		t.Errorf("two packages: %d slots, want 2", slots(j))
	}
	if i := slices.Index(cmd.Args, "-p"); i < 0 || cmd.Args[i+1] != "2" {
		t.Errorf("-p should be min(slots, packages)=2: %v", cmd.Args)
	}
	j.Release()

	for _, c := range [][]string{{"build", "./..."}, {"vet", "./..."}, {"test", "./internal/app/e2e/"}, {"test", "-tags", "pg", "./internal/q"}} {
		_, j = prep(Auto, c...)
		if slots(j) != 4 {
			t.Errorf("go %v: %d slots, want 4 (heavy)", c, slots(j))
		}
		j.Release()
	}

	cmd, j = prep(Medium, "test", "-p", "1", "./internal/slow")
	if slots(j) != 2 || strings.Count(strings.Join(cmd.Args, " "), " -p ") != 1 {
		t.Errorf("override or explicit -p ignored: %d slots %v", slots(j), cmd.Args)
	}
	j.Release()
}

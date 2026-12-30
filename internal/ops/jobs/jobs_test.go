package jobs

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

type rig struct {
	t       *testing.T
	dir     string
	clk     *clock.Fake
	stores  *sqlite.Stores
	run     *Runner
	jobs    []schema.Job
	ctx     context.Context
	results chan string // one per finished run
	checked chan struct{}
	every   time.Duration
	mu      sync.Mutex // jobs log from their own goroutines
	log     []string
	// resultLogged, when set, is called on the job's goroutine after its result line
	resultLogged func()
}

func newRig(t *testing.T) *rig {
	return newRigAt(t, time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local)) // a Sunday
}

func newRigAt(t *testing.T, start time.Time) *rig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &rig{t: t, dir: t.TempDir(), clk: clock.NewFake(start), ctx: ctx, results: make(chan string, 100), checked: make(chan struct{}, 1000)}
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), r.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	t.Cleanup(func() { // runs first: nothing is left running
		cancel()
		if r.run != nil {
			r.run.Stop()
		}
	})
	r.stores = s
	return r
}

// job adds a daily job at 11:00 whose program is a shell script.
func (r *rig) job(name, script string) *schema.Job {
	p := filepath.Join(r.dir, name+".sh")
	testkit.WriteFileMode(r.t, p, "#!/bin/sh\ncd '"+r.dir+"'\n"+script, 0o700)
	r.jobs = append(r.jobs, schema.Job{Name: name, Program: p, At: "11:00"})
	return &r.jobs[len(r.jobs)-1]
}

// start is a daemon starting: a new Runner over the same state.
func (r *rig) start() {
	r.run = &Runner{every: r.every, checked: func() {
		select {
		case r.checked <- struct{}{}:
		default: // only one test counts the looks
		}
	}}
	r.run.Start(r.ctx, r.jobs, r.dir, r.stores.Global, r.stores.Work, r.clk, func(s string) {
		r.mu.Lock()
		r.log = append(r.log, s)
		r.mu.Unlock()
		for _, result := range []string{resultOK, resultFailed, resultTimeout, resultUnstarted, resultInterrupted} {
			if name, ok := strings.CutSuffix(s, ": "+result); ok {
				r.results <- strings.TrimPrefix(name, "job ")
				if r.resultLogged != nil {
					r.resultLogged()
				}
			}
		}
	})
}

func (r *rig) restart() {
	r.run.Stop()
	r.start()
}

// armed waits until gocron has a timer for the job's next slot, so that moving
// the clock reaches it. A run re-arms on gocron's own goroutine.
func (r *rig) armed(name string) {
	r.run.mu.Lock()
	job := r.run.jobs[name]
	r.run.mu.Unlock()
	ctx, cancel := hangGuard()
	defer cancel()
	for {
		at, err := job.NextRun()
		if err != nil {
			r.t.Fatal(err)
		}
		if at.After(r.clk.Now()) {
			return
		}
		if ctx.Err() != nil {
			r.t.Fatalf("job %q: next slot not armed; next run %v at %v; log %q", name, at, r.clk.Now(), r.lines())
		}
		runtime.Gosched()
	}
}

// ran waits for n runs to finish and for their next slots to be armed.
func (r *rig) ran(n int) {
	ctx, cancel := hangGuard()
	defer cancel()
	var got []string
	for range n {
		select {
		case name := <-r.results:
			got = append(got, name)
			r.armed(name)
		case <-ctx.Done():
			var names []string
			for _, j := range r.jobs {
				names = append(names, j.Name)
			}
			r.t.Fatalf("no result %d of %d from jobs %q (got %q): a firing was lost; log %q", len(got)+1, n, names, got, r.lines())
		}
	}
}

// hangGuard bounds a wait on the real world, so that a lost firing fails the
// test instead of running into the job limit of CI.
func hangGuard() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 20*time.Second) // hang-guard
}

// bounded runs a wait that cannot be cancelled, such as on a fifo.
func (r *rig) bounded(what string, wait func()) {
	r.t.Helper()
	ctx, cancel := hangGuard()
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
		r.t.Fatalf("%s: nothing happened; log %q", what, r.lines())
	}
}

func (r *rig) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.log)
}

// pass moves the clock and waits for the n runs that starts.
func (r *rig) pass(d time.Duration, n int) {
	r.clk.Advance(d)
	r.ran(n)
}

func (r *rig) logged(part string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Contains(strings.Join(r.log, "\n"), part)
}

func (r *rig) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.dir, name))
	return string(b)
}

func (r *rig) notes() []note.Note {
	n, err := note.Store{DB: r.stores.Work, Clock: r.clk}.Open(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r *rig) done(id int64) {
	if err := (note.Store{DB: r.stores.Work, Clock: r.clk}).Done(context.Background(), id); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) status() string { return strings.Join(r.run.Lines(r.stores.Global), "\n") }

func (r *rig) fifo(name string) string {
	p := filepath.Join(r.dir, name)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		r.t.Fatal(err)
	}
	return p
}

// hold adds a job that says it runs and then blocks with a child of its own.
// The returned func, called after a tick, waits for it to run; its reader
// ends only when the script and its child are both dead.
func (r *rig) hold(name string) (*schema.Job, func() *bufio.Reader) {
	p := r.fifo(name + ".alive")
	j := r.job(name, "exec 3>"+name+".alive\necho run >>"+name+".ran\necho started >&3\nsleep 600\necho unreachable\n")
	return j, func() *bufio.Reader {
		var err error
		rd := r.open(name, p)
		r.bounded("job "+name+" did not say it started", func() { _, err = rd.ReadString('\n') })
		if err != nil {
			r.t.Fatal(err)
		}
		r.armed(name)
		return rd
	}
}

// open waits for the job's script to open its fifo.
func (r *rig) open(job, path string) *bufio.Reader {
	r.t.Helper()
	var f *os.File
	var err error
	r.bounded("job "+job+" was not started", func() { f, err = os.Open(path) })
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = f.Close() })
	return bufio.NewReader(f)
}

func (r *rig) allDead(job string, rd *bufio.Reader) {
	r.t.Helper()
	var err error
	r.bounded("job "+job+" or its child still runs", func() { _, err = io.ReadAll(rd) })
	if err != nil {
		r.t.Fatal(err)
	}
}

func TestScheduledJobsRunsOncePerSlot(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo \"$1\" >>ran\n").Args = []string{"with space"}
	r.start()
	if want := "下次 2026-12-27 11:00"; !strings.Contains(r.status(), want) {
		t.Fatalf("status = %q, want %q", r.status(), want)
	}
	r.pass(59*time.Minute, 0)
	r.pass(time.Minute, 1)
	r.pass(time.Minute, 0)
	r.restart()
	if r.logged("slot missed") {
		t.Fatalf("the slot ran again after a restart: %q", r.log)
	}
	r.pass(time.Hour, 0)
	if got := r.read("ran"); got != "with space\n" {
		t.Fatalf("ran = %q, want one run", got)
	}
	r.pass(24*time.Hour, 1)
	if got := r.read("ran"); got != "with space\nwith space\n" {
		t.Fatalf("ran = %q, want the next day's run", got)
	}
	if n := r.notes(); len(n) != 0 {
		t.Errorf("success left notes: %+v", n)
	}
}

func TestScheduledJobsNewJobWaitsForItsNextSlot(t *testing.T) {
	r := newRig(t)
	r.clk.Advance(3 * time.Hour) // 13:00: today's slot passed before the job existed
	r.job("backup", "echo x >>ran\n")
	r.start()
	if r.logged("slot missed") || !strings.Contains(r.status(), "尚未运行；下次 2026-12-28 11:00") {
		t.Fatalf("status = %q, log = %q", r.status(), r.log)
	}
}

func TestScheduledJobsMissedSlotRunsOnce(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo x >>ran\n")
	r.start()
	r.run.Stop()
	r.clk.Advance(75 * time.Hour) // down across three slots
	r.start()
	r.ran(1)
	r.restart()
	r.run.Stop()
	if got := r.read("ran"); got != "x\n" {
		t.Fatalf("ran = %q, want one catch-up run", got)
	}
}

// The clock can move past several slots at once while the daemon runs.
func TestScheduledJobsClockJumpRunsOnce(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo x >>ran\n")
	r.start()
	r.pass(75*time.Hour, 1)
	status := r.status()
	r.run.Stop() // waits for any run the jump started
	if got := r.read("ran"); got != "x\n" || !strings.Contains(status, "下次 2026-12-31 11:00") {
		t.Fatalf("ran = %q, status = %q", got, status)
	}
}

func TestScheduledJobsDaylightSavingChangeRunsDaily(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	r := newRigAt(t, time.Date(2027, 3, 13, 12, 0, 0, 0, newYork))
	r.job("backup", "echo x >>ran\n").At = "02:30" // does not exist on 2027-03-14
	r.start()
	r.pass(24*time.Hour, 1)
	r.pass(24*time.Hour, 1)
	if got := r.read("ran"); got != "x\nx\n" || !strings.Contains(r.status(), "下次 2027-03-16 02:30") {
		t.Fatalf("ran = %q, status = %q", got, r.status())
	}
}

func TestScheduledJobsWeekly(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo x >>ran\n").Weekday = "sunday"
	r.start()
	r.pass(time.Hour, 1) // Sunday 11:00
	for range 6 {
		r.pass(24*time.Hour, 0)
	}
	if want := "下次 2027-01-03 11:00"; !strings.Contains(r.status(), want) {
		t.Errorf("status = %q, want %q", r.status(), want)
	}
	r.pass(24*time.Hour, 1)
	if got := r.read("ran"); got != "x\nx\n" {
		t.Fatalf("ran = %q, want the two Sundays' runs", got)
	}
}

func TestScheduledJobsNoOverlapAndNoBlocking(t *testing.T) {
	r := newRig(t)
	j, running := r.hold("slow")
	j.Timeout = schema.Duration(1000 * time.Hour)
	r.job("quick", "echo x >>quick.ran\n")
	r.start()
	r.pass(time.Hour, 1) // quick finishes although slow blocks
	running()
	r.pass(24*time.Hour, 1)
	r.bounded("the slot of job slow was not skipped", func() {
		for !r.logged("job slow: still running, slot skipped") {
			runtime.Gosched()
		}
	})
	if got := r.read("slow.ran"); got != "run\n" {
		t.Errorf("the running job was started again: %q", got)
	}
	if got := r.read("quick.ran"); got != "x\nx\n" {
		t.Errorf("the other job ran %q", got)
	}
}

func TestScheduledJobsTimeoutKillsProcessGroup(t *testing.T) {
	r := newRig(t)
	j, running := r.hold("slow")
	j.Timeout = schema.Duration(10 * time.Minute)
	r.start()
	r.pass(time.Hour, 0)
	rd := running()
	r.clk.Advance(10 * time.Minute)
	r.allDead("slow", rd)
	r.ran(1)
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "slow") || !strings.Contains(n[0].Text, "超时") {
		t.Fatalf("notes = %+v", n)
	}
	if !strings.Contains(r.status(), "超时") {
		t.Errorf("status = %q", r.status())
	}
}

func TestScheduledJobsFailureLeavesOneOpenNote(t *testing.T) {
	r := newRig(t)
	r.job("backup", "i=0; while [ $i -lt 30 ]; do echo line-$i; i=$((i+1)); done; echo boom-stderr >&2\nexit 3\n")
	r.start()
	r.pass(time.Hour, 1)
	r.pass(24*time.Hour, 1)
	n := r.notes()
	if len(n) != 1 {
		t.Fatalf("notes = %+v, want one open note", n)
	}
	for _, want := range []string{"backup", "退出码 3", "line-29", "boom-stderr", "jobs/backup.log"} {
		if !strings.Contains(n[0].Text, want) {
			t.Errorf("note lacks %q: %q", want, n[0].Text)
		}
	}
	if strings.Contains(n[0].Text, "line-0\n") {
		t.Errorf("note carries the whole output: %q", n[0].Text)
	}
	if !strings.Contains(r.status(), "失败（退出码 3）") {
		t.Errorf("status = %q", r.status())
	}
	r.done(n[0].ID)
	r.pass(24*time.Hour, 1)
	if n := r.notes(); len(n) != 1 {
		t.Errorf("after the note was done, a new failure left %d notes", len(n))
	}
}

func TestScheduledJobsProgramThatCannotStart(t *testing.T) {
	r := newRig(t)
	r.jobs = []schema.Job{{Name: "gone", Program: filepath.Join(r.dir, "missing"), At: "11:00"}}
	r.start()
	r.pass(time.Hour, 1)
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "无法启动") || !strings.Contains(n[0].Text, "missing") {
		t.Fatalf("notes = %+v", n)
	}
	if !strings.Contains(r.status(), "无法启动") {
		t.Errorf("status = %q", r.status())
	}
}

// A slot can come while the run before it still returns from its result line: it
// must run (D-698).
func TestScheduledJobsSlotAfterResultLineRuns(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo x >>ran\n")
	release := make(chan struct{})
	var first atomic.Bool
	r.resultLogged = func() {
		if first.CompareAndSwap(false, true) {
			<-release
		}
	}
	r.start()
	t.Cleanup(func() { close(release) }) // before the rig stops the daemon
	r.pass(time.Hour, 1)
	r.pass(24*time.Hour, 1) // the first run has not returned
	if got := r.read("ran"); got != "x\nx\n" {
		t.Fatalf("ran = %q, want both days' runs", got)
	}
}

// gocron runs the watch every hour.
func TestScheduledJobsWatchIsScheduled(t *testing.T) {
	r := newRig(t)
	r.job("backup", "exit 0\n")
	r.start()
	at, err := r.run.jobs[watchName].NextRun()
	if err != nil || !at.Equal(r.clk.Now().Add(time.Hour)) {
		t.Fatalf("next look at %v, %v", at, err)
	}
	r.clk.Advance(time.Hour)
	r.bounded("the watch did not look", func() { <-r.checked })
}

func TestScheduledJobsStaleSuccessIsNoted(t *testing.T) {
	r := newRig(t)
	r.every = 100000 * time.Hour // the test looks itself
	j, running := r.hold("slow")
	j.Timeout = schema.Duration(1000 * time.Hour)
	r.start()
	r.pass(time.Hour, 0)
	running()
	look := func(d time.Duration) []note.Note {
		r.clk.Advance(d)
		r.run.watch(r.ctx)
		return r.notes()
	}
	if n := look(46 * time.Hour); len(n) != 0 { // not yet two days since it was configured
		t.Fatalf("notes before two periods: %+v", n)
	}
	n := look(2 * time.Hour)
	if len(n) != 1 || !strings.Contains(n[0].Text, "slow") || !strings.Contains(n[0].Text, "超过两个周期") {
		t.Fatalf("notes = %+v", n)
	}
	r.done(n[0].ID)
	if n := look(23 * time.Hour); len(n) != 0 {
		t.Errorf("the note came back within the same period: %+v", n)
	}
	if n := look(time.Hour); len(n) != 1 {
		t.Errorf("after a period, %d notes", len(n))
	}
}

// What a script leaves running ends with it.
func TestScheduledJobsLeftoverChildIsKilled(t *testing.T) {
	r := newRig(t)
	p := r.fifo("child.alive")
	r.job("leaves", "exec 3>child.alive\nsleep 600 &\necho left\n")
	r.start()
	r.clk.Advance(time.Hour)
	r.allDead("leaves", r.open("leaves", p))
	r.ran(1)
	if n := r.notes(); len(n) != 0 || !strings.Contains(r.read("logs/jobs/leaves.log"), "left") {
		t.Errorf("a script that exited 0: notes %+v, status %q", n, r.status())
	}
}

func TestScheduledJobsShutdownIsNoted(t *testing.T) {
	r := newRig(t)
	_, running := r.hold("slow")
	r.start()
	r.pass(time.Hour, 0)
	rd := running()
	r.run.Stop() // waits for the run
	r.allDead("slow", rd)
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "被中断") {
		t.Fatalf("notes = %+v", n)
	}
	r.start()
	if r.logged("slot missed") || !strings.Contains(r.status(), "被中断") {
		t.Errorf("status = %q, log = %q", r.status(), r.log)
	}
}

// A daemon that died without stopping leaves the run marked as running.
func TestScheduledJobsCrashLeftoverIsNoted(t *testing.T) {
	r := newRig(t)
	_, running := r.hold("slow")
	r.start()
	r.pass(time.Hour, 0)
	running()
	dead := r.run
	t.Cleanup(dead.Stop)
	r.start()
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "被中断") {
		t.Fatalf("notes = %+v", n)
	}
	if r.logged("slot missed") {
		t.Errorf("the slot ran again: %q", r.log)
	}
}

func TestScheduledJobsEnvironment(t *testing.T) {
	t.Setenv("FOREMAN_TEST_SECRET", "not-for-jobs")
	r := newRig(t)
	r.job("env", "echo \"secret=$FOREMAN_TEST_SECRET home=$HOME extra=$EXTRA\" >env.out\n").Env = map[string]string{"EXTRA": "yes-please"}
	r.start()
	r.pass(time.Hour, 1)
	want := "secret= home=" + os.Getenv("HOME") + " extra=yes-please\n"
	if got := r.read("env.out"); got != want {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestScheduledJobsOutputStaysLocalAndCapped(t *testing.T) {
	r := newRig(t)
	r.job("loud", "echo first-line\nhead -c 300000 /dev/zero | tr '\\0' 'a'\necho\necho last-line\nexit 1\n")
	r.start()
	r.pass(time.Hour, 1)
	p := filepath.Join(r.dir, "logs", "jobs", "loud.log")
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	body := r.read("logs/jobs/loud.log")
	if st.Mode().Perm() != 0o600 || len(body) > 70_000 || !strings.Contains(body, "last-line") || strings.Contains(body, "first-line") {
		t.Errorf("log mode %v, %d bytes", st.Mode().Perm(), len(body))
	}
	n := r.notes()
	if len(n) != 1 || len(n[0].Text) > note.MaxText || !strings.Contains(n[0].Text, "last-line") {
		t.Fatalf("notes = %d", len(n))
	}
	if all := strings.Join(r.log, "\n"); all == "" || strings.Contains(all, "last-line") {
		t.Errorf("daemon log = %q", all)
	}
}

// The daemon can stop before the program is started.
func TestScheduledJobsStoppedBeforeStartIsInterrupted(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	o := execute(ctx, ctx, schema.Job{Name: "a", Program: "/bin/sh"})
	if o.result != resultInterrupted {
		t.Errorf("result = %q (%s)", o.result, o.problem)
	}
}

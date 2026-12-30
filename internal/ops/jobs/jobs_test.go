package jobs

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

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

type rig struct {
	t      *testing.T
	dir    string
	clk    *clock.Fake
	stores *sqlite.Stores
	run    *Runner
	jobs   []schema.Job
	ctx    context.Context
	wg     sync.WaitGroup
	mu     sync.Mutex // jobs log from their own goroutines
	log    []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local) // a Sunday
	r := &rig{t: t, dir: t.TempDir(), clk: clock.NewFake(start), run: &Runner{}, ctx: context.Background()}
	s, err := sqlite.Open(r.ctx, filepath.Join(t.TempDir(), "db"), r.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.wg.Wait(); _ = s.Close() })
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

func (r *rig) tick() {
	r.run.Tick(r.ctx, r.jobs, r.dir, r.stores.Global, r.stores.Work, r.clk, &r.wg, func(s string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.log = append(r.log, s)
	})
}

// pass moves the clock, ticks and waits for what that started.
func (r *rig) pass(d time.Duration) {
	r.clk.Advance(d)
	r.tick()
	r.wg.Wait()
}

func (r *rig) restart() { r.run = &Runner{} }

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
		f, err := os.Open(p)
		if err != nil {
			r.t.Fatal(err)
		}
		r.t.Cleanup(func() { _ = f.Close() })
		rd := bufio.NewReader(f)
		if _, err := rd.ReadString('\n'); err != nil {
			r.t.Fatal(err)
		}
		return rd
	}
}

func allDead(t *testing.T, rd *bufio.Reader) {
	t.Helper()
	if _, err := io.ReadAll(rd); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledJobsRunsOncePerSlot(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo \"$1\" >>ran\n").Args = []string{"with space"}
	r.pass(0) // first sight: today's 11:00 has not come
	r.pass(59 * time.Minute)
	if got := r.read("ran"); got != "" {
		t.Fatalf("ran before its time: %q", got)
	}
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.restart()
	r.pass(time.Hour)
	if got := r.read("ran"); got != "with space\n" {
		t.Fatalf("ran = %q, want one run", got)
	}
	r.pass(24 * time.Hour)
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
	r.pass(0)
	if got := r.read("ran"); got != "" {
		t.Fatalf("a newly configured job ran at once: %q", got)
	}
}

func TestScheduledJobsMissedSlotRunsOnce(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo x >>ran\n")
	r.pass(0)
	r.restart()
	r.pass(75 * time.Hour) // down across three slots
	r.pass(time.Minute)
	if got := r.read("ran"); got != "x\n" {
		t.Fatalf("ran = %q, want one catch-up run", got)
	}
}

func TestScheduledJobsWeekly(t *testing.T) {
	r := newRig(t)
	r.job("backup", "echo x >>ran\n").Weekday = "sunday"
	r.pass(0)
	r.pass(time.Hour) // Sunday 11:00
	for range 6 {
		r.pass(24 * time.Hour)
	}
	if got := r.read("ran"); got != "x\n" {
		t.Fatalf("ran = %q, want only Sunday's run", got)
	}
	if want := "下次 2027-01-03 11:00"; !strings.Contains(r.status(), want) {
		t.Errorf("status = %q, want %q", r.status(), want)
	}
	r.pass(24 * time.Hour)
	if got := r.read("ran"); got != "x\nx\n" {
		t.Fatalf("ran = %q, want the next Sunday's run", got)
	}
}

func TestScheduledJobsNoOverlapAndNoBlocking(t *testing.T) {
	r := newRig(t)
	ctx, stop := context.WithCancel(r.ctx)
	r.ctx = ctx
	j, running := r.hold("slow")
	j.Timeout = schema.Duration(1000 * time.Hour)
	quick := r.fifo("quick.done")
	r.job("quick", "echo x >>quick.ran\necho ok >quick.done\n")
	r.tick()
	r.clk.Advance(time.Hour)
	r.tick() // returns although slow blocks
	running()
	if _, err := os.ReadFile(quick); err != nil { // the other job ran meanwhile
		t.Fatal(err)
	}
	r.clk.Advance(24 * time.Hour)
	r.tick()
	if got := r.read("slow.ran"); got != "run\n" {
		t.Errorf("the running job was started again: %q", got)
	}
	stop()
	r.wg.Wait()
}

func TestScheduledJobsTimeoutKillsProcessGroup(t *testing.T) {
	r := newRig(t)
	j, running := r.hold("slow")
	j.Timeout = schema.Duration(10 * time.Minute)
	r.tick()
	r.clk.Advance(time.Hour)
	r.tick()
	rd := running()
	r.clk.Advance(10 * time.Minute)
	allDead(t, rd)
	r.wg.Wait()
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
	r.pass(0)
	r.pass(time.Hour)
	r.pass(24 * time.Hour)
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
	r.pass(24 * time.Hour)
	if n := r.notes(); len(n) != 1 {
		t.Errorf("after the note was done, a new failure left %d notes", len(n))
	}
}

func TestScheduledJobsProgramThatCannotStart(t *testing.T) {
	r := newRig(t)
	r.jobs = []schema.Job{{Name: "gone", Program: filepath.Join(r.dir, "missing"), At: "11:00"}}
	r.pass(0)
	r.pass(time.Hour)
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "无法启动") || !strings.Contains(n[0].Text, "missing") {
		t.Fatalf("notes = %+v", n)
	}
	if !strings.Contains(r.status(), "无法启动") {
		t.Errorf("status = %q", r.status())
	}
}

func TestScheduledJobsStaleSuccessIsNoted(t *testing.T) {
	r := newRig(t)
	ctx, stop := context.WithCancel(r.ctx)
	r.ctx = ctx
	j, running := r.hold("slow")
	j.Timeout = schema.Duration(1000 * time.Hour)
	r.tick()
	r.clk.Advance(time.Hour)
	r.tick()
	running()
	r.clk.Advance(46 * time.Hour) // not yet two days since it was configured
	r.tick()
	if n := r.notes(); len(n) != 0 {
		t.Fatalf("notes before two periods: %+v", n)
	}
	r.clk.Advance(2 * time.Hour)
	r.tick()
	r.tick()
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "slow") || !strings.Contains(n[0].Text, "超过两个周期") {
		t.Fatalf("notes = %+v", n)
	}
	r.done(n[0].ID)
	r.tick()
	if n := r.notes(); len(n) != 0 {
		t.Errorf("the note came back within the same slot: %+v", n)
	}
	stop()
	r.wg.Wait()
}

func TestScheduledJobsShutdownIsNoted(t *testing.T) {
	r := newRig(t)
	ctx, stop := context.WithCancel(r.ctx)
	r.ctx = ctx
	_, running := r.hold("slow")
	r.tick()
	r.clk.Advance(time.Hour)
	r.tick()
	rd := running()
	stop()
	allDead(t, rd)
	r.wg.Wait()
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "被中断") {
		t.Fatalf("notes = %+v", n)
	}
	r.ctx = context.Background()
	r.restart()
	r.pass(time.Minute)
	if got := r.read("slow.ran"); got != "run\n" {
		t.Errorf("the interrupted slot ran again: %q", got)
	}
	if !strings.Contains(r.status(), "被中断") {
		t.Errorf("status = %q", r.status())
	}
}

// A daemon that died without stopping leaves the run marked as running.
func TestScheduledJobsCrashLeftoverIsNoted(t *testing.T) {
	r := newRig(t)
	ctx, stop := context.WithCancel(r.ctx)
	defer stop()
	r.ctx = ctx
	_, running := r.hold("slow")
	r.tick()
	r.clk.Advance(time.Hour)
	r.tick()
	running()
	r.restart()
	r.tick()
	n := r.notes()
	if len(n) != 1 || !strings.Contains(n[0].Text, "被中断") {
		t.Fatalf("notes = %+v", n)
	}
	if got := r.read("slow.ran"); got != "run\n" {
		t.Errorf("the slot ran again: %q", got)
	}
}

func TestScheduledJobsEnvironment(t *testing.T) {
	t.Setenv("FOREMAN_TEST_SECRET", "not-for-jobs")
	r := newRig(t)
	r.job("env", "echo \"secret=$FOREMAN_TEST_SECRET home=$HOME extra=$EXTRA\" >env.out\n").Env = map[string]string{"EXTRA": "yes-please"}
	r.pass(0)
	r.pass(time.Hour)
	want := "secret= home=" + os.Getenv("HOME") + " extra=yes-please\n"
	if got := r.read("env.out"); got != want {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestScheduledJobsOutputStaysLocalAndCapped(t *testing.T) {
	r := newRig(t)
	r.job("loud", "echo first-line\nhead -c 300000 /dev/zero | tr '\\0' 'a'\necho\necho last-line\nexit 1\n")
	r.pass(0)
	r.pass(time.Hour)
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

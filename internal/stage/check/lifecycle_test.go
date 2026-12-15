package check

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fakeShm is a SysV segment table: segment 50 appears once the first listing
// (the baseline taken before the command) is over, as one a command leaked.
type fakeShm struct {
	calls   int
	removed []int
}

func (f *fakeShm) List() ([]launch.ShmSeg, error) {
	f.calls++
	segs := []launch.ShmSeg{{ID: 1, Nattch: 1, CreatorAlive: true}} // the production Postgres
	if f.calls > 1 && !slices.Contains(f.removed, 50) {
		segs = append(segs, launch.ShmSeg{ID: 50, Nattch: 0})
	}
	return segs, nil
}

func (f *fakeShm) Remove(id int) error { f.removed = append(f.removed, id); return nil }

func readLog(t *testing.T, r Request) string {
	t.Helper()
	b := testkit.ReadFile(t, filepath.Join(r.RunDir, L0LogFile))
	return b
}

// D-325: after an L0 command ends, leaked segments are removed and the L0 log
// says so in one line. D-367: a child left holding the output pipe is no infra.
func TestL0SweepsLeakedSharedMemoryAndReportsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	shm := &fakeShm{}
	w.env.Launcher = launch.Launcher{PassThrough: true, Shm: shm, KillGrace: time.Millisecond}
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "sleep 300 & echo built-ok"}}
	ev, err := Run(context.Background(), w.env, req)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if !slices.Equal(shm.removed, []int{50}) {
		t.Errorf("removed %v, want only the leaked segment 50 (not the production one, id 1)", shm.removed)
	}
	if log := readLog(t, req); strings.Count(log, "removed 1 leftover SysV shared memory segment") != 1 || !strings.Contains(log, "\nbuilt-ok\n") {
		t.Errorf("l0.log lacks the one-line cleanup report:\n%s", log)
	}
}

// D-325: a command killed at the time limit is cleaned up like any other: its
// group is terminated and the sweep still runs although the context is done.
func TestL0TimeoutStillSweepsSharedMemory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	shm := &fakeShm{}
	fake := clock.NewFake(time.Unix(1_800_000_000, 0))
	w.env.Launcher = launch.Launcher{PassThrough: true, Shm: shm, Clock: fake}
	driveClock(t, fake) // the sweep waits on it for the session's last members (D-442)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	fifo := filepath.Join(w.root, "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // the command says it runs; then the time limit hits
		if f, err := os.Open(fifo); err == nil {
			_, _ = f.Read(make([]byte, 1))
			f.Close()
		}
		cancel()
	}()
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "echo go > " + fifo + "; sleep 300"}}
	ev, err := Run(ctx, w.env, req)
	if err != nil || ev.Name != model.EventInfra {
		t.Fatalf("event %+v err %v, want an infra event for the killed command", ev, err)
	}
	if !slices.Equal(shm.removed, []int{50}) {
		t.Errorf("removed %v after the timeout, want [50]", shm.removed)
	}
	if log := readLog(t, req); !strings.Contains(log, "removed 1 leftover SysV shared memory segment") {
		t.Errorf("l0.log lacks the cleanup report:\n%s", log)
	}
}

// D-325: a process that left the command's group (a pg_ctl postmaster calls
// setsid) but still carries the run's TMPDIR is terminated when the command
// ends, and the log reports it.
func TestL0TerminatesProcessesThatEscapedTheGroup(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	fake := clock.NewFake(time.Unix(1_800_000_000, 0))
	w.env.Launcher = launch.Launcher{PassThrough: true, Shm: &fakeShm{}, Clock: fake}
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	tmp, err := launch.ShortTmpPath(req.RunID, req.RunDir)
	if err != nil {
		t.Fatal(err)
	}
	stray := exec.Command(os.Args[0])
	stray.Env = []string{"FM_TEST_BLOCK=1", "TMPDIR=" + tmp}
	stray.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hold, err := stray.StdinPipe() // kept open: the stray lives until the cleanup ends it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hold.Close() })
	if err := stray.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- stray.Wait() }()
	t.Cleanup(func() { _ = stray.Process.Kill() })
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() { // drives the injected clock the cleanup polls on
		for {
			select {
			case <-stop:
				return
			default:
				fake.AdvanceToNext(150 * time.Millisecond)
				runtime.Gosched()
			}
		}
	}()
	req.Commands = [][]string{{"sh", "-c", "exit 0"}}
	ev, err := Run(context.Background(), w.env, req)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if werr := <-exited; werr == nil {
		t.Error("the stray exited cleanly, want it terminated by the cleanup")
	}
	if log := readLog(t, req); !strings.Contains(log, "terminated 1 stray process") {
		t.Errorf("l0.log lacks the stray report:\n%s", log)
	}
}

// driveClock lets every wait on fake end as soon as it is asked for, until the
// test ends.
func driveClock(t *testing.T, fake *clock.Fake) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				fake.AdvanceToNext(time.Hour)
				runtime.Gosched()
			}
		}
	}()
}

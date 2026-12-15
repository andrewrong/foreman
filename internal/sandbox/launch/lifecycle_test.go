package launch

import (
	"context"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// readLine reads one "<word>\n" line from r.
func readLine(t *testing.T, r io.Reader, want string) {
	t.Helper()
	buf := make([]byte, len(want)+1)
	if _, err := io.ReadFull(r, buf); err != nil || string(buf) != want+"\n" {
		t.Fatalf("read %q (%v), want %q", buf, err, want)
	}
}

func startGroup(t *testing.T, ctx context.Context, r ExecRunner, script string) (Process, *os.File) {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close() })
	proc, err := r.Start(ctx, Spec{Path: "/bin/sh", Args: []string{"-c", script}, Env: []string{"PATH=/bin:/usr/bin"}, Stdout: pw})
	if err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	t.Cleanup(func() { _ = proc.Kill() })
	return proc, pr
}

const termHandler = `trap 'echo term; exit 0' TERM; echo ready; sleep 300 & wait`

// D-325: a cancelled L0 command first gets SIGTERM for its whole group, so a
// graceful child (embedded Postgres) can clean up before anything is killed.
func TestExecRunnerCancelSendsSigtermFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := clock.NewFake(time.Unix(1_000_000, 0))
	proc, out := startGroup(t, ctx, ExecRunner{Clock: fake}, termHandler)
	readLine(t, out, "ready")
	cancel()
	readLine(t, out, "term") // the handler ran: SIGTERM, not SIGKILL, was delivered
	_, _ = proc.Wait()
}

const termIgnorer = `trap 'echo ignored' TERM; echo ready; while :; do sleep 300 & wait $!; done`

// D-325: a group that ignores SIGTERM is killed when the grace period (default
// 10s, on the injected clock) has passed, not before.
func TestExecRunnerKillsGroupAfterGrace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := clock.NewFake(time.Unix(1_000_000, 0))
	proc, out := startGroup(t, ctx, ExecRunner{Clock: fake}, termIgnorer)
	readLine(t, out, "ready")
	exited := make(chan Exit, 1)
	go func() { ex, _ := proc.Wait(); exited <- ex }()
	cancel()
	readLine(t, out, "ignored") // TERM arrived and was survived
	fake.Advance(9 * time.Second)
	select {
	case <-exited:
		t.Fatal("killed before the grace period ended")
	default:
	}
	if err := syscall.Kill(proc.Pid(), 0); err != nil {
		t.Fatalf("process gone before the grace period ended: %v", err)
	}
	fake.Advance(time.Second)
	if ex := <-exited; !ex.Signaled {
		t.Errorf("exit %+v, want killed by SIGKILL after the grace", ex)
	}
}

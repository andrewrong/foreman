package reap

import (
	"io"
	"os"
	"os/exec"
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

// D-325 (pg_ctl-started postmasters leave the process group with setsid):
// ReapStrays finds them by the run's TMPDIR, sends SIGTERM, and kills only the
// ones still alive after the grace period.
func TestReapStraysTermsThenKillsAfterGrace(t *testing.T) {
	tmp := t.TempDir()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	// The test binary itself, not /bin/sh: `ps -E` cannot show the environment
	// of an Apple platform binary (see TestMain).
	stray := exec.Command(os.Args[0])
	stray.Env = []string{"FM_TEST_BLOCK=ignoreterm", "TMPDIR=" + tmp}
	stray.Stdout = pw
	stray.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outside the command's group, as a postmaster is
	if err := stray.Start(); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	exited := make(chan error, 1)
	go func() { exited <- stray.Wait() }()
	t.Cleanup(func() { _ = stray.Process.Kill() })
	readLine(t, pr, "ready")

	fake := clock.NewFake(time.Unix(1_000_000, 0))
	type res struct {
		n   int
		err error
	}
	done := make(chan res, 1)
	go func() { n, err := ReapStrays(fake, 10*time.Second, nil, tmp); done <- res{n, err} }()
	readLine(t, pr, "ignored") // SIGTERM first
	select {
	case <-done:
		t.Fatal("ReapStrays returned while the stray was alive inside the grace period")
	default:
	}
	for {
		select {
		case r := <-done:
			if r.err != nil || r.n != 1 {
				t.Fatalf("ReapStrays = %d, %v; want 1 stray", r.n, r.err)
			}
			if err := <-exited; err == nil {
				t.Error("stray exited cleanly, want SIGKILL after the grace")
			}
			return
		default:
			fake.AdvanceToNext(time.Hour)
		}
	}
}

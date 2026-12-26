package check

import (
	"context"
	"os"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// exclusiveFree reports whether a sweep could lock dir for deletion now.
func exclusiveFree(t *testing.T, dir string) bool {
	t.Helper()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

// heldSpy records, while the health check prepares its checkout, whether its
// run directory can be locked for deletion.
type heldSpy struct {
	t    *testing.T
	dir  string
	free *bool
}

func (s heldSpy) Toolchain(context.Context, string) (launch.Toolchain, error) {
	*s.free = exclusiveFree(s.t, s.dir)
	return launch.Toolchain{}, nil
}

// test:health-check-dir-marked-in-use (D-629): a running health check holds the
// in-use lock of its run directory, and not after it ended.
func TestHealthCheckDirMarkedInUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.healthReq(w.fetchHead(), []string{"true"})
	free := true
	w.env.Toolchain = heldSpy{t, req.RunDir, &free}
	if h, err := RunHealth(context.Background(), w.env, req); err != nil || !h.OK {
		t.Fatalf("health %+v err %v", h, err)
	}
	if free {
		t.Error("the run directory was not held during the check")
	}
	if !exclusiveFree(t, req.RunDir) {
		t.Error("the run directory is still held after the check")
	}
}

package verify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// test:verify-holds-go-cache-lock (D-599): a command of foreman verify holds
// the shared in-use lock of its GOCACHE while it runs.
func TestVerifyHoldsGoCacheLock(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(t.TempDir(), "gocache")
	t.Setenv("GOCACHE", cache)
	up, release := filepath.Join(dir, "up"), filepath.Join(dir, "go")
	for _, f := range []string{up, release} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &runner{ctx: context.Background()}
	r.repo.Root = dir
	done := make(chan error, 1)
	go func() {
		_, err := r.exec(nil, []string{"sh", "-c", "echo up >" + up + "; cat " + release + " >/dev/null"})
		done <- err
	}()
	f, err := os.Open(up)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Read(make([]byte, 3))
	f.Close()
	if _, _, _, err := shorttmp.TrimGoCache(cache, time.Unix(1_800_000_000, 0), time.Hour, 0); !errors.Is(err, shorttmp.ErrGoCacheInUse) {
		t.Errorf("trim while a verify command runs: err %v, want ErrGoCacheInUse", err)
	}
	w, err := os.OpenFile(release, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

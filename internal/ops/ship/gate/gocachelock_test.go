package gate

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

// test:ship-gate-holds-go-cache-lock (D-599): a gate command that uses a
// GOCACHE holds the cache's shared in-use lock while it runs (a trim finds the
// cache in use) and the lock is gone once it ends.
func TestShipGateHoldsGoCacheLock(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(t.TempDir(), "gocache")
	g := New(Config{Dir: dir, Env: []string{"GOCACHE=" + cache}})
	fifoUp, fifoGo := filepath.Join(dir, "up"), filepath.Join(dir, "go")
	for _, f := range []string{fifoUp, fifoGo} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := g.sh(context.Background(), dir, nil, "sh", "-c", "echo up >"+fifoUp+"; cat "+fifoGo+" >/dev/null")
		done <- err
	}()
	if _, err := openRead(fifoUp); err != nil { // the command is running
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	if _, _, _, err := shorttmp.TrimGoCache(cache, now, time.Hour, 0); !errors.Is(err, shorttmp.ErrGoCacheInUse) {
		t.Errorf("trim while a gate command runs: err %v, want ErrGoCacheInUse", err)
	}
	if err := writeClose(fifoGo); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := shorttmp.TrimGoCache(cache, now, time.Hour, 0); err != nil {
		t.Errorf("trim after the command ended: %v", err)
	}
}

func openRead(p string) (int, error) {
	f, err := os.Open(p)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	b := make([]byte, 8)
	return f.Read(b)
}

func writeClose(p string) error {
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

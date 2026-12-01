package launch

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// publish makes a fake warm version id the live one through the production
// swap, with one entry in each cache directory.
func publish(t *testing.T, master, id string) {
	t.Helper()
	stage := filepath.Join(master, ".staging-"+id)
	for _, d := range []string{"gocache", "gomodcache"} {
		if err := os.MkdirAll(filepath.Join(stage, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, d, "e-"+id), []byte(id), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := swapIn(master, stage); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestWarmVersionHeldByTwoRunsSurvivesSwap(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	a, err := LeaseWarm(e.master)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LeaseWarm(e.master)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != b.Name {
		t.Fatalf("two runs on one live version got %s and %s", a.Name, b.Name)
	}
	publish(t, e.master, "2")
	old := filepath.Join(e.master, a.Name)
	if live, _ := LiveVersion(e.master); live == a.Name {
		t.Fatal("the swap did not change the live version")
	}
	if !exists(filepath.Join(old, "gocache", "e-1")) {
		t.Fatal("a leased version was removed by the swap")
	}
	a.Close()
	if !exists(old) {
		t.Fatal("the version was removed while another run still held it")
	}
	c, err := LeaseWarm(e.master)
	if err != nil || c.Name == a.Name {
		t.Fatalf("a new run leased %v, %v: want the new live version", c, err)
	}
	b.Close()
	if exists(old) {
		t.Error("the old version stays after its last lease was released")
	}
	c.Close()
}

func TestWarmPlainDirectoryBecomesVersionWithoutRebuild(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	plain := filepath.Join(e.master, "warm")
	if err := os.MkdirAll(filepath.Join(plain, "gocache"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(plain, "gocache", "entry")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(f)
	l, err := LeaseWarm(e.master)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	after, err := os.Stat(filepath.Join(e.master, "warm", "gocache", "entry"))
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("the plain warm directory was copied or rebuilt: %v", err)
	}
	if fi, _ := os.Lstat(plain); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("warm is not a link after migration")
	}
}

// TestDetachedSessionKeepsWarmVersionLeased: the session inherits the lease,
// so a swap and a pruning pass (what a restarted foremand does) cannot remove
// the version it reads; it goes once the session has ended.
func TestDetachedSessionKeepsWarmVersionLeased(t *testing.T) {
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	fifo := filepath.Join(e.root, "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	pol := e.policy(t)
	d := Detached{RunDir: pol.RunTmp(), StdoutPath: filepath.Join(e.root, "out"), StderrPath: filepath.Join(e.root, "err")}
	h, err := Launcher{PassThrough: true}.StartDetached(pol, []string{"/bin/sh", "-c", `cat "$1" >/dev/null`, "sh", fifo}, d)
	if err != nil {
		t.Fatal(err)
	}
	leased := filepath.Join(e.master, "v-1")
	publish(t, e.master, "2") // foremand's own lease is already closed
	pruneVersions(e.master)
	if !exists(filepath.Join(leased, "gocache", "e-1")) {
		t.Fatal("the version of a live detached session was removed")
	}
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	<-h.Done()
	pruneVersions(e.master)
	if exists(leased) {
		t.Error("the version stays after the session ended")
	}
}

// TestReusedRunDirLeasesSameVersionWhileItExists: a retry in a reused run
// directory goes back to the version its private uv links point into; once
// that is gone it takes the live one.
func TestReusedRunDirLeasesSameVersionWhileItExists(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	pol := e.policy(t)
	l := Launcher{GoCacheProg: os.Args[0]}
	first, _ := l.leaseWarm(pol, false)
	if first == nil {
		t.Fatal("no lease")
	}
	publish(t, e.master, "2")
	again, _ := l.leaseWarm(pol, false)
	if again == nil || again.Name != first.Name {
		t.Fatalf("retry leased %v, want %s again", again, first.Name)
	}
	again.Close()
	first.Close() // last holder: v-1 is removed
	third, _ := l.leaseWarm(pol, false)
	if third == nil || third.Name == first.Name {
		t.Fatalf("after the version is gone a retry leased %v, want the live one", third)
	}
	third.Close()
}

func TestLeaseWithoutWarmCacheIsNil(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	if l, _ := (Launcher{}).leaseWarm(e.policy(t), false); l != nil {
		t.Error("lease without a warm cache")
	}
}

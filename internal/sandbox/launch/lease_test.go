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

// TestRetryMarkerPlantedBySessionIsIgnored: a session can write its run dir,
// so nothing in it may steer foremand (which is not sandboxed): a planted
// marker naming a path outside the project cache must not be leased, created
// or allowed for reading.
func TestRetryMarkerPlantedBySessionIsIgnored(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	pol := e.policy(t)
	outside := filepath.Join(e.root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	rel, _ := filepath.Rel(e.master, outside)
	secret := filepath.Join(e.root, "secret")
	if err := os.WriteFile(secret, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".warm-version"} {
		for _, planted := range []string{rel, "../x", "v-1/../../outside"} {
			os.Remove(filepath.Join(pol.GoCache(), "..", name))
			if err := os.WriteFile(filepath.Join(filepath.Dir(pol.GoCache()), name), []byte(planted), 0o600); err != nil {
				t.Fatal(err)
			}
			l, p := (Launcher{GoCacheProg: os.Args[0]}).leaseWarm(pol, false)
			if l == nil || l.Name != "v-1" || p.WarmDir() != l.Dir {
				t.Fatalf("planted %q: leased %v, want the live version", planted, l)
			}
			l.Close()
			if exists(filepath.Join(outside, ".leases")) {
				t.Fatalf("planted %q: a lease file was created outside the project cache", planted)
			}
		}
	}
	// A symlink in the marker's old place must not make foremand write through it.
	link := filepath.Join(filepath.Dir(pol.GoCache()), ".warm-version")
	os.Remove(link)
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	l, _ := (Launcher{GoCacheProg: os.Args[0]}).leaseWarm(pol, false)
	l.Close()
	if b, _ := os.ReadFile(secret); string(b) != "x" {
		t.Errorf("foremand wrote through a symlink planted by the session: %q", b)
	}
}

func TestLeaseVersionRejectsNamesThatAreNotVersionDirectories(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	outside := filepath.Join(e.root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.master, "v-evil")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.master, "v-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../outside", "outside", "v-1/..", "v-evil", "v-file", "v-none", "", ".", "v-1/gocache"} {
		if l, err := LeaseVersion(e.master, name); err == nil {
			l.Close()
			t.Errorf("LeaseVersion(%q) succeeded", name)
		}
	}
	if exists(filepath.Join(outside, ".leases")) || exists(filepath.Join(e.master, "v-none")) {
		t.Error("a rejected name still created files")
	}
}

// A cache directory that is a link (planted by a session in a reused run dir)
// is replaced by a real private one, never filled through the link.
func TestPlantedCacheLinkIsReplacedNotFilled(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	pol := e.policy(t)
	outside := filepath.Join(e.root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, pol.GoCache()); err != nil {
		t.Fatal(err)
	}
	l, _ := (Launcher{GoCacheProg: os.Args[0]}).leaseWarm(pol, false)
	prepareCaches(pol, l, false)
	l.Close()
	if fi, err := os.Lstat(pol.GoCache()); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("GOCACHE is still a link: %v", err)
	}
	if n := len(files(t, outside)); n != 0 {
		t.Errorf("foremand wrote %d files through the planted link", n)
	}
}

// TestStaleFarmLinkRemovalLeavesTargetAlone: dropStaleFarms must remove a
// planted link, never what it points at.
func TestStaleFarmLinkRemovalLeavesTargetAlone(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	pol := e.policy(t)
	outside := filepath.Join(e.root, "outside")
	if err := os.MkdirAll(filepath.Join(outside, uvLinked), 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, uvLinked, "keep")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range pol.LangCaches() {
		dst := pol.LangCache(name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if os.Symlink(outside, dst) != nil {
			t.Fatal("symlink")
		}
	}
	dropStaleFarms(pol)
	if !exists(keep) {
		t.Fatal("dropStaleFarms removed the target of a planted link")
	}
}

// TestLeaseFileIsOutsideTheReadableVersion: D-178 ③, nothing inside a version
// (readable by sessions) is a lock a session could hold exclusively; a lock held
// on a lease file by someone else makes the launch fail within bounded retries
// (the Run then starts with empty caches), and a removed version's lease file is
// deleted with it.
func TestLeaseFileIsOutsideTheReadableVersion(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	v1, _ := LiveVersion(e.master)
	l, err := LeaseVersion(e.master, v1)
	if err != nil {
		t.Fatal(err)
	}
	publish(t, e.master, "2") // v1 is no longer live
	v2, _ := LiveVersion(e.master)
	for _, p := range []string{filepath.Join(l.Dir, ".lease"), filepath.Join(e.master, v2, ".lease")} {
		if exists(p) {
			t.Errorf("lease file %s is inside a version a session can read", p)
		}
	}
	if !exists(filepath.Join(e.master, leasesDirName, v1)) {
		t.Error("no lease file under master/.leases")
	}
	// A holder of an exclusive lock on the lease file: the launch gives up.
	f, err := openLeaseFile(e.master, v2)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if l2, err := LeaseVersion(e.master, v2); err == nil {
		l2.Close()
		t.Error("leased a version whose lease file is held exclusively")
	}
	f.Close()
	l.Close() // v-1 is not live and now unleased: removed with its lease file
	if exists(filepath.Join(e.master, v1)) || exists(filepath.Join(e.master, leasesDirName, v1)) {
		t.Error("removed version left its directory or lease file")
	}
	if _, err := LeaseVersion(e.master, v1); err == nil {
		t.Error("a removed version was leased")
	}
}

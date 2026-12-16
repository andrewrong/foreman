package supervise

import (
	"os"
	"testing"
	"time"
)

// stamp is an mtime no real write can have, so a rewrite is visible without a
// clock or a sleep.
func stamp() time.Time { return time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC) }

func statOf(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

// test:keeper-state-write-on-change (D-488): the keeper's periodic state files
// (run/checks.json, run/docker-watch.json, run/state.json) are replaced only
// when their bytes would differ; a write of the same state leaves the file
// itself (inode, mtime) alone, a changed state is written whole.
func TestKeeperStateWriteOnChange(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		path  func(string) string
		write func(string, int)
		read  func(string) int
	}{
		{"checks", checkPath,
			func(dir string, n int) { WriteChecks(dir, CheckState{HealthBad: n}) },
			func(dir string) int { return ReadChecks(dir).HealthBad }},
		{"docker-watch", dockerPath,
			func(dir string, n int) { WriteDocker(dir, DockerState{State: DockerStopped, Since: since, Bad: n}) },
			func(dir string) int { st, _ := ReadDocker(dir); return st.Bad }},
		{"state", statePath,
			func(dir string, n int) {
				WriteState(dir, State{Reason: ReasonHealth, Since: since.Add(time.Duration(n))})
			},
			func(dir string) int { st, _ := ReadState(dir); return int(st.Since.Sub(since)) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.write(dir, 1)
			if err := os.Chtimes(c.path(dir), stamp(), stamp()); err != nil {
				t.Fatal(err)
			}
			first := statOf(t, c.path(dir))

			c.write(dir, 1)
			second := statOf(t, c.path(dir))
			if !second.ModTime().Equal(stamp()) || !os.SameFile(first, second) {
				t.Fatalf("identical state rewrote the file: mtime %v, same file %v", second.ModTime(), os.SameFile(first, second))
			}

			c.write(dir, 2)
			third := statOf(t, c.path(dir))
			if got := c.read(dir); got != 2 || third.ModTime().Equal(stamp()) {
				t.Fatalf("changed state: read %d, mtime %v; want 2 and a fresh mtime", got, third.ModTime())
			}
			if _, err := os.Stat(c.path(dir) + ".tmp"); err == nil {
				t.Fatal("temp file left behind")
			}
		})
	}
}

// A file removed behind the keeper's back (clearState, the owner) is written
// again by the next write of the same state: the comparison is with the disk.
func TestKeeperStateWriteOnChangeRewritesRemovedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := State{Reason: ReasonStart}
	WriteState(dir, st)
	clearState(dir)
	WriteState(dir, st)
	if got, ok := ReadState(dir); !ok || got.Reason != ReasonStart {
		t.Fatalf("state after remove and same write = %+v %v", got, ok)
	}
}

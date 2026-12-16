package dockerway_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// test:docker-watch-writes-only-on-change (D-488): the keeper's watch runs
// every minute, but a round that sees the same thing as the last one leaves
// run/docker-watch.json itself alone; one that sees something new writes it.
func TestDockerWatchWritesOnlyOnChange(t *testing.T) {
	t.Parallel()
	r := watchRig(t)
	file := filepath.Join(r.svc.Dir, "run", supervise.DockerFileName)
	r.tick()
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	r.tick() // still running, same verdict
	after, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(old) || !os.SameFile(before, after) {
		t.Fatalf("an unchanged watch round rewrote %s: mtime %v", supervise.DockerFileName, after.ModTime())
	}

	r.dock.cs = []fakeC{{Name: "web-1", State: "exited"}}
	r.tick()
	if st, _ := supervise.ReadDocker(r.svc.Dir); st.State != supervise.DockerStopped || st.Bad != 1 {
		t.Fatalf("a changed watch round was not written: %+v", st)
	}
}

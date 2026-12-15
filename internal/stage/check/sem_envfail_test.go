package check

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/reap"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// leakedSem holds an orphan Postgres semaphore set (id 70) next to a set of
// another program (id 71) that existed before the command.
type leakedSem struct {
	removed []int
	pg      bool
}

func (f *leakedSem) List() ([]reap.SemSet, error) {
	sets := []reap.SemSet{{ID: 71, Nsems: 3}}
	if len(f.removed) == 0 {
		sets = append(sets, reap.SemSet{ID: 70, Nsems: 17})
	}
	return sets, nil
}
func (f *leakedSem) PgRunning() (bool, error) { return f.pg, nil }
func (f *leakedSem) Remove(id int) error      { f.removed = append(f.removed, id); return nil }

// test:l0-sweeps-orphan-sem (D-447 1): a check run removes the orphan Postgres
// semaphore set an earlier run left, spares another program's set, and the L0
// log says so.
func TestL0SweepsOrphanSem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sem := &leakedSem{}
	w.env.Launcher = launch.Launcher{PassThrough: true, Shm: &orphanShm{}, Sem: sem, Clock: clock.NewFake(time.Unix(1_800_000_000, 0))}
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "exit 0"}}
	ev, err := Run(context.Background(), w.env, req)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	if len(sem.removed) != 1 || sem.removed[0] != 70 {
		t.Errorf("removed %v, want only the orphan 70", sem.removed)
	}
	if log := readLog(t, req); !strings.Contains(log, "removed 1 orphan SysV semaphore set(s) [70]") {
		t.Errorf("l0.log lacks the semaphore report:\n%s", log)
	}
}

// semFailure is an embedded Postgres whose semaphores could not be created (host
// out of kern.sysv.semmns; real log of 2026-12-15, privacy-scrubbed).
const semFailure = "--- FAIL: TestStoreMigrates (0.42s)\n" +
	"    store_test.go:31: initdb: FATAL:  could not create semaphores: No space left on device\n" +
	"        DETAIL:  Failed system call was semget(5432001, 17, 03600).\n" +
	"        HINT:  This error does *not* mean that you have run out of disk space.  It occurs when either the system limit for the maximum number of semaphore sets (SEMMNI), or the system wide maximum number of semaphores (SEMMNS), would be exceeded.\n" +
	"FAIL\nFAIL\texample.test/app/store\t0.50s\n"

// test:l0-sem-exhaustion-is-infra (D-447 2): a failing L0 command whose output says
// semaphores could not be created is an infra event (no repair round, B45), not a
// check failure.
func TestL0SemExhaustionIsInfra(t *testing.T) {
	t.Parallel()
	for name, log := range map[string]string{
		"named test":   semFailure,
		"no test name": "FATAL:  could not create semaphores: No space left on device\nFAIL\texample.test/app/store\t0.50s\n",
		"go caller":    "--- FAIL: TestSem (0.00s)\n    sem_test.go:12: semget: no space left on device\nFAIL\nFAIL\texample.test/app/store\t0.50s\n",
	} {
		w := newWorld(t)
		w.env.Launcher = launch.Launcher{PassThrough: true, Shm: &orphanShm{}, Sem: &leakedSem{pg: true}, Clock: clock.NewFake(time.Unix(1_800_000_000, 0))}
		w.commit(map[string]string{"sum.go": sumGo("a + b")})
		req := w.req()
		req.Commands = [][]string{logCmd(log)}
		ev, err := Run(context.Background(), w.env, req)
		if err != nil || ev.Name != model.EventInfra || !strings.HasPrefix(ev.Detail, EnvDetailPrefix) {
			t.Errorf("%s: event %+v err %v, want an environment infra event", name, ev, err)
		}
	}
}

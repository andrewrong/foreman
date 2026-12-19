package check

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// orphanShm holds an orphan Postgres segment (id 60) that already existed before
// the command, next to the production one and another program's.
type orphanShm struct{ removed []int }

func (f *orphanShm) List() ([]launch.ShmSeg, error) {
	segs := []launch.ShmSeg{{ID: 1, Nattch: 1, Size: 56, CreatorAlive: true}, {ID: 61, Size: 4096}}
	if !slices.Contains(f.removed, 60) {
		segs = append(segs, launch.ShmSeg{ID: 60, Size: 56})
	}
	return segs, nil
}

func (f *orphanShm) Remove(id int) error { f.removed = append(f.removed, id); return nil }

// sweepRun is a passing check run whose launcher sweeps leaked SysV objects; it
// returns the request so the test reads the L0 log.
func sweepRun(t *testing.T, l launch.Launcher) Request {
	t.Helper()
	w := newWorld(t)
	l.Clock = clock.NewFake(time.Unix(1_800_000_000, 0))
	w.env.Launcher = l
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "exit 0"}}
	if ev, err := Run(context.Background(), w.env, req); err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	return req
}

// test:l0-sweeps-orphan-shm (D-355 1): a check run removes the orphan segment an
// earlier run or crash left and the L0 log says so.
func TestL0SweepsOrphanShm(t *testing.T) {
	t.Parallel()
	shm := &orphanShm{}
	req := sweepRun(t, launch.Launcher{PassThrough: true, Shm: shm})
	if !slices.Equal(shm.removed, []int{60}) {
		t.Errorf("removed %v, want only the old orphan 60", shm.removed)
	}
	if log := readLog(t, req); !strings.Contains(log, "removed 1 orphan SysV shared memory segment(s) [60]") {
		t.Errorf("l0.log lacks the orphan report:\n%s", log)
	}
}

// shmFailure is one failing test of an embedded Postgres whose SysV segment
// could not be created (host out of kern.sysv.shmmni, D-325; privacy-scrubbed).
const shmFailure = "--- FAIL: TestStoreMigrates (0.42s)\n" +
	"    store_test.go:31: initdb: FATAL:  could not create shared memory segment: No space left on device\n" +
	"        DETAIL:  Failed system call was shmget(key=1234, size=56, 03600).\n"

// test:health-env-shmget-split (D-355 2): a test whose own output says shmget
// failed is environment-class; it does not make the other failing tests so. A
// log that names no failing test is judged whole.
func TestHealthEnvShmgetSplit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()
	run := func(log string) Health { return healthFailure(t, w, head, log) }
	const pkg = "FAIL\nFAIL\texample.test/app/store\t0.50s\n"

	mixed := run(shmFailure + "--- FAIL: TestSum (0.00s)\n    sum_test.go:9: got 1, want 3\n" + pkg)
	if mixed.Env || len(mixed.Failing) != 1 || !slices.Equal(mixed.Failing[0].Tests, []string{"TestSum"}) {
		t.Errorf("mixed log: env %v failing %+v, want only TestSum as a real failure", mixed.Env, mixed.Failing)
	}
	for name, log := range map[string]string{
		"only shm tests": shmFailure + pkg,
		"no test named":  "FATAL:  could not create shared memory segment: No space left on device\n" + pkg,
		"go caller":      "--- FAIL: TestAttach (0.00s)\n    shm_test.go:12: shmget: no space left on device\n" + pkg,
	} {
		h := run(log)
		if !h.Env || len(h.Failing) != 0 || !strings.HasPrefix(h.Detail, EnvDetailPrefix) {
			t.Errorf("%s: %+v, want an environment failure", name, h)
		}
	}
}

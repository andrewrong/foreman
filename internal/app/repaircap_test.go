package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

func manyFailures(prefix string, n int) []stagecheck.PkgFailure {
	var fs []stagecheck.PkgFailure
	for i := 1; i <= n; i++ {
		fs = append(fs, stagecheck.PkgFailure{Pkg: fmt.Sprintf("example.test/%s%02d", prefix, i), Tests: []string{"TestA", "TestB"}})
	}
	return fs
}

func (r *healthRig) goals() (out []string) {
	r.t.Helper()
	err := r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT json_extract(spec, '$.goal') FROM requirements ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g string
			if err := rows.Scan(&g); err != nil {
				return err
			}
			out = append(out, g)
		}
		return rows.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *healthRig) routing() failure.Routing {
	rep := &failure.Repairs{DB: r.stores.Global, Work: r.stores.Work, Clock: r.clk, Sched: func() *sched.Scheduler { return r.sched }, Logf: r.t.Logf}
	return failure.Routing{Project: "a", Healthy: r.app.Projects[0].health.PassedAt, Issues: r.issues, Repairs: rep}
}

func (r *healthRig) healthTick(head string, fs []stagecheck.PkgFailure) {
	r.t.Helper()
	r.script.head = head
	r.script.failing[head] = fs
	r.app.HealthTick(context.Background(), io.Discard)
}

func (r *healthRig) drop(id string) {
	r.t.Helper()
	err := r.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET dropped_reason = 'owner' WHERE id = ?`, id)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *healthRig) sigRecords() (n int) {
	r.t.Helper()
	err := r.stores.Global.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COUNT(*) FROM meta WHERE key LIKE 'repair/a/%'`).Scan(&n)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

// test:repair-cap-one-per-failure (D-321 1): a health failure of 22 packages
// makes one repair requirement that names every package and test.
func TestRepairCapOnePerFailure(t *testing.T) {
	r := newHealthRig(t)
	r.healthTick("b1b1b1b1b1b1b1b1", manyFailures("pkg", 22))
	gs := r.goals()
	if len(gs) != 1 {
		t.Fatalf("%d requirements, want 1: %q", len(gs), r.requirements())
	}
	// The goal is limited to 500 characters; the acceptance carries the full list.
	all := gs[0] + r.query(`SELECT json_extract(spec, '$.outcome') FROM requirements WHERE id = 'R-a-1'`)
	for _, f := range manyFailures("pkg", 22) {
		if !strings.Contains(all, f.Pkg+": TestA, TestB") {
			t.Fatalf("goal and acceptance do not name %s and its tests: %s", f.Pkg, all)
		}
	}
	if !strings.Contains(gs[0], "without weakening them") {
		t.Errorf("goal lost the do-not-weaken wording: %s", gs[0])
	}
	if got := r.query(`SELECT json_extract(spec, '$.change') FROM requirements WHERE id = 'R-a-1'`); !strings.Contains(got, "example.test/pkg22") {
		t.Errorf("change list %s lacks the last package", got)
	}
}

// test:repair-cap-open-blocks-new (D-321 2, 4): while the repair is open, a later
// health failure and a baseline failure create nothing but are recorded; the
// repair itself is still not excused, other steps still are.
func TestRepairCapOpenBlocksNew(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	r.healthTick("b1b1b1b1b1b1b1b1", manyFailures("pkg", 3))
	before := r.sigRecords()
	r.healthTick("c2c2c2c2c2c2c2c2", manyFailures("other", 2))
	rt := r.routing()
	if !rt.MainFailed(ctx, stagecheck.MainFailure{Step: "R-a-9/S1", Failures: manyFailures("third", 2)}) {
		t.Error("another requirement was not excused for a failure on the base")
	}
	if got := r.goals(); len(got) != 1 {
		t.Fatalf("%d requirements while one repair is open, want 1", len(got))
	}
	if after := r.sigRecords(); after <= before {
		t.Errorf("new failures not recorded: %d records before, %d after", before, after)
	}
	if rt.MainFailed(ctx, stagecheck.MainFailure{Step: "R-a-1/S1", Failures: manyFailures("pkg", 3)}) {
		t.Error("the repair requirement's own step was excused for the failures it must fix")
	}
}

// test:repair-cap-recreate-after-close (D-321 3): once the open repair is dropped
// the next failure, even the same tests, makes one new requirement.
func TestRepairCapRecreateAfterClose(t *testing.T) {
	r := newHealthRig(t)
	r.healthTick("b1b1b1b1b1b1b1b1", manyFailures("pkg", 3))
	r.drop("R-a-1")
	r.healthTick("c2c2c2c2c2c2c2c2", manyFailures("pkg", 3))
	gs := r.goals()
	if len(gs) != 2 || !strings.Contains(gs[1], "example.test/pkg03") {
		t.Fatalf("goals after drop %q, want a second repair naming the packages", gs)
	}
	r.healthTick("d3d3d3d3d3d3d3d3", manyFailures("pkg", 3))
	if got := r.goals(); len(got) != 2 {
		t.Errorf("%d requirements while the second repair is open, want 2", len(got))
	}
}

// test:repair-cap-baseline-path (D-321 2): the baseline MainFailed path makes one
// requirement for all packages and respects the same cap.
func TestRepairCapBaselinePath(t *testing.T) {
	ctx := context.Background()
	r := newHealthRig(t)
	rt := r.routing()
	rt.MainFailed(ctx, stagecheck.MainFailure{Step: "R-a-7/S1", Failures: manyFailures("pkg", 5)})
	rt.MainFailed(ctx, stagecheck.MainFailure{Step: "R-a-8/S1", Failures: manyFailures("more", 5)})
	gs := r.goals()
	if len(gs) != 1 || !strings.Contains(gs[0], "example.test/pkg05") {
		t.Fatalf("goals %q, want one repair naming all packages", gs)
	}
	r.healthTick("b1b1b1b1b1b1b1b1", manyFailures("health", 2)) // the health path is capped by the same open repair
	if got := r.goals(); len(got) != 1 {
		t.Errorf("%d requirements, want 1", len(got))
	}
}

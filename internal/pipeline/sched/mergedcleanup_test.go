package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// dirCleaner removes session repositories from the real disk; PR and branch
// calls are never made for a merged requirement, so they fail the test.
type dirCleaner struct {
	t       *testing.T
	failing map[string]bool
}

func (c *dirCleaner) RemoveSessionRepo(dir string) error {
	if c.failing[dir] {
		return errors.New("disk busy")
	}
	return os.RemoveAll(dir)
}

func (c *dirCleaner) PRClose(context.Context, string, int) error {
	c.t.Error("PRClose on a merged requirement")
	return nil
}

func (c *dirCleaner) RefDelete(context.Context, string, string) error {
	c.t.Error("RefDelete on a merged requirement")
	return nil
}

func (c *dirCleaner) SweepRefs(context.Context, string, bool, int) error { return nil }

// mergedEnv is a scheduler whose project cleans real directories under home;
// every requirement has its session repository on disk, a merged pull request
// and only finished steps.
func mergedEnv(t *testing.T, ids ...string) (*Scheduler, *dirCleaner, map[string]string) {
	t.Helper()
	tp := newTestProject()
	c := &dirCleaner{t: t, failing: map[string]bool{}}
	p := tp.project("p")
	p.Cleanup = c
	p.Slots = Slots{REST: "github/rest", Write: "github/content-create", Merge: "local/slots/merge/p"}
	s, home := multiEnv(t, p)
	dirs := map[string]string{}
	for _, id := range ids {
		dir := filepath.Join(home, "projects", "p", "sessions", id)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f.go"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		dirs[id] = dir
		req := model.Requirement{ID: id, Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "foreman/" + id, Size: "s", Status: "submitted"}
		if err := state.InsertRequirement(context.Background(), s.d.DB, req); err != nil {
			t.Fatal(err)
		}
		// a finished build step and the merged integrate step DT-2 created before the merge
		for _, st := range []model.Step{
			{ID: id + "/S1", ReqID: id, Type: "build", Goal: "g", State: "done", Stage: "review"},
			{ID: id + "/S2", ReqID: id, Type: "integrate", Goal: "integrate", State: "done", Stage: "merge"},
		} {
			if err := state.InsertStep(context.Background(), s.d.DB, s.d.Clock, st); err != nil {
				t.Fatal(err)
			}
		}
		execSQL(t, s, `UPDATE requirements SET session_repo = ?, session_repo_state = 'active' WHERE id = ?`, dir, id)
		execSQL(t, s, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES (?, 7, ?, 'abc', 'merged')`, id, "foreman/"+id)
	}
	return s, c, dirs
}

func repoState(t *testing.T, s *Scheduler, id string) string {
	t.Helper()
	var st string
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT session_repo_state FROM requirements WHERE id = ?`, id).Scan(&st)
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// test:reconcile-merged-session-cleanup (D-179): the first reconciler pass
// after the merge deletes the session repository of a merged requirement and
// marks it released; a requirement with a live Run, with an unfinished step,
// or with a pull request that is not merged keeps its directory; a second
// pass does nothing more.
func TestReconcileMergedSessionCleanup(t *testing.T) {
	ctx := context.Background()
	s, _, dirs := mergedEnv(t, "R-p-1", "R-p-2", "R-p-3", "R-p-4")
	execSQL(t, s, `INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at)
		VALUES ('u2', 'R-p-2', 'coder', 'pending', 1, '/r/u2', 1, 't')`)
	if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, model.Step{ID: "R-p-3/S3", ReqID: "R-p-3", Type: "build", Goal: "g", State: "queued"}); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE pull_requests SET state = 'open' WHERE req_id = 'R-p-4'`)
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(dirs["R-p-1"]) || repoState(t, s, "R-p-1") != "released" {
		t.Errorf("merged requirement: dir exists=%v state=%s", exists(dirs["R-p-1"]), repoState(t, s, "R-p-1"))
	}
	for _, id := range []string{"R-p-2", "R-p-3", "R-p-4"} {
		if !exists(dirs[id]) || repoState(t, s, id) != "active" {
			t.Errorf("%s must keep its session repository", id)
		}
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if repoState(t, s, "R-p-1") != "released" {
		t.Error("second pass changed the released requirement")
	}
}

// A failed deletion keeps the requirement active and is tried again on the
// next pass, without holding back the others.
func TestReconcileMergedSessionCleanupRetries(t *testing.T) {
	ctx := context.Background()
	s, c, dirs := mergedEnv(t, "R-p-1", "R-p-2")
	c.failing[dirs["R-p-1"]] = true
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if repoState(t, s, "R-p-1") != "active" || !exists(dirs["R-p-1"]) {
		t.Error("failed deletion must stay active")
	}
	if repoState(t, s, "R-p-2") != "released" || exists(dirs["R-p-2"]) {
		t.Error("a failure held back the other requirement")
	}
	delete(c.failing, dirs["R-p-1"])
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if repoState(t, s, "R-p-1") != "released" || exists(dirs["R-p-1"]) {
		t.Error("retry did not delete")
	}
}

// One pass deletes at most mergedCleanPerPass session repositories, so the
// first start after a deployment with many merged requirements does not stall
// the loop; later passes finish the rest.
func TestReconcileMergedSessionCleanupBounded(t *testing.T) {
	ctx := context.Background()
	var ids []string
	for i := 1; i <= mergedCleanPerPass+3; i++ {
		ids = append(ids, fmt.Sprintf("R-p-%d", i))
	}
	s, _, dirs := mergedEnv(t, ids...)
	removed := func() (n int) {
		for _, d := range dirs {
			if !exists(d) {
				n++
			}
		}
		return n
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := removed(); got != mergedCleanPerPass {
		t.Fatalf("first pass removed %d, want %d", got, mergedCleanPerPass)
	}
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := removed(); got != len(ids) {
		t.Fatalf("second pass: %d of %d removed", got, len(ids))
	}
}

// Work that comes back after the release (a rework) gets a new session
// repository; one that is still active is used as is.
func TestSessionRepoRecreatedAfterRelease(t *testing.T) {
	ctx := context.Background()
	s, _, dirs := mergedEnv(t, "R-p-1")
	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if repoState(t, s, "R-p-1") != "released" {
		t.Fatal("not released")
	}
	req, err := s.loadReq(ctx, "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := s.ensureSessionRepo(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	ws := s.pj("R-p-1").Workspace.(*recWorkspace)
	if len(ws.created) != 1 || repo != dirs["R-p-1"] || repoState(t, s, "R-p-1") != "active" {
		t.Errorf("created=%v repo=%s state=%s", ws.created, repo, repoState(t, s, "R-p-1"))
	}
	req, _ = s.loadReq(ctx, "R-p-1")
	if _, err := s.ensureSessionRepo(ctx, req); err != nil || len(ws.created) != 1 {
		t.Errorf("an active session repo was created again: %v %v", ws.created, err)
	}
}

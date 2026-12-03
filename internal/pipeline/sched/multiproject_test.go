package sched

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// recWorkspace records the session repositories asked of one project.
type recWorkspace struct{ created []string }

func (w *recWorkspace) CreateSessionRepo(_ context.Context, reqID, dir string) (string, error) {
	w.created = append(w.created, reqID+" in "+dir)
	return dir, nil
}
func (*recWorkspace) Diff(context.Context, DiffSpec) string { return "" }

type nopCheck struct{}

func (nopCheck) Run(context.Context, CheckJob) (model.Event, error) { return model.Event{}, nil }

type nopIntegrate struct{}

func (nopIntegrate) Run(context.Context, IntegrateJob) (IntegrateResult, error) {
	return IntegrateResult{}, nil
}

type nopMerge struct{}

func (nopMerge) Run(context.Context, MergeJob) (MergeResult, error) { return MergeResult{}, nil }

// testProject is a project whose stages only record what they were asked.
type testProject struct {
	code *countingStage
	ws   *recWorkspace
}

func (tp testProject) project(name string) Project {
	return Project{Name: name, Forge: idleForge{}, Workspace: tp.ws, Code: tp.code, Review: &countingStage{},
		Check: nopCheck{}, Integrate: nopIntegrate{}, Merge: nopMerge{}}
}

func newTestProject() testProject { return testProject{code: &countingStage{}, ws: &recWorkspace{}} }

// multiEnv is one Scheduler serving several projects over real stores and one
// Gate with a single session worker.
func multiEnv(t *testing.T, projects ...Project) (*Scheduler, string) {
	t.Helper()
	return multiEnvMeters(t, meter.NewStore(), projects...)
}

// multiEnvMeters is multiEnv over the given meter store, for tests that feed the Gate readings.
func multiEnvMeters(t *testing.T, meters *meter.Store, projects ...Project) (*Scheduler, string) {
	t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.OpenTemplated(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	mc := meter.DefaultConfig()
	mc.SessionSlots = 1
	g := gate.New(gate.Options{Clock: clk, Config: mc, Meters: meters, Ledger: ledger.New()})
	home := t.TempDir()
	s, err := New(Deps{DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Gate: g, Meters: meters,
		Home: home, Procs: noPids{}, Projects: projects, Spawn: func(f func()) { f() }}) // inline: the L0 run ends inside the Tick
	if err != nil {
		t.Fatal(err)
	}
	return s, home
}

func stepRowOf(t *testing.T, s *Scheduler, id string) (state, reason string) {
	t.Helper()
	var r sql.NullString
	err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT state, reason FROM steps WHERE id = ?`, id).Scan(&state, &r)
	})
	if err != nil {
		t.Fatal(err)
	}
	return state, r.String
}

// test:multi-project-schedule (D-100 ①): one scheduler serves several
// projects. Workers are shared, so with one worker free the P0 requirement of
// one project goes before the P2 requirement of another, whatever the order of
// the projects; each requirement runs on the stages, workspace and directories
// of its own project, and the project a lease is for is the requirement's.
func TestMultiProjectSchedule(t *testing.T) {
	ctx := context.Background()
	a, b := newTestProject(), newTestProject()
	s, home := multiEnv(t, a.project("a"), b.project("b"))
	putInbox(t, home, "a.json", inboxDraft("R-a-1", "s"))
	putInbox(t, home, "b.json", inboxDraft("R-b-1", "s"))
	if handled, err := s.Drafts().Inbox(ctx); err != nil || !handled {
		t.Fatalf("inbox = %v, %v", handled, err)
	}
	err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET priority = 'P0' WHERE id = 'R-b-1'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := stepRowOf(t, s, "R-b-1/S1"); st != "running" {
		t.Errorf("the P0 step of project b is %s, want running on the only worker", st)
	}
	if st, reason := stepRowOf(t, s, "R-a-1/S1"); st == "running" {
		t.Errorf("the P2 step of project a is running too (%s): the workers are shared", reason)
	}
	if b.code.starts != 1 || a.code.starts != 0 {
		t.Errorf("code sessions started: a %d, b %d; want b's stage alone", a.code.starts, b.code.starts)
	}
	if len(a.ws.created) != 0 || len(b.ws.created) != 1 ||
		!strings.HasSuffix(filepath.ToSlash(b.ws.created[0]), "/projects/b/sessions/R-b-1") {
		t.Errorf("session repos: a %q, b %q; want one for R-b-1 under projects/b", a.ws.created, b.ws.created)
	}
}

// /new needs the project name once several are served; the numbers of a
// project that is a prefix of another do not mix.
func TestMultiProjectIntakeNew(t *testing.T) {
	ctx := context.Background()
	s, _ := multiEnv(t, newTestProject().project("foo"), newTestProject().project("foo-1"))
	if _, err := s.Drafts().IntakeNew(ctx, ""); !errors.Is(err, lifecycle.ErrProjectRequired) || !strings.Contains(err.Error(), "foo, foo-1") {
		t.Errorf("no project with two served: %v, want lifecycle.ErrProjectRequired naming both", err)
	}
	if _, err := s.Drafts().IntakeNew(ctx, "bar"); !errors.Is(err, lifecycle.ErrUnknownProject) {
		t.Errorf("unknown project: %v", err)
	}
	var got []string
	for _, p := range []string{"foo-1", "foo-1", "foo", "foo"} {
		id, err := s.Drafts().IntakeNew(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if want := "R-foo-1-1 R-foo-1-2 R-foo-1 R-foo-2"; strings.Join(got, " ") != want {
		t.Errorf("ids %q, want %q (R-foo-1-2 is project foo-1's)", strings.Join(got, " "), want)
	}
	// One served project keeps the old shorthand.
	one, _ := multiEnv(t, newTestProject().project("only"))
	if id, err := one.Drafts().IntakeNew(ctx, ""); err != nil || id != "R-only-1" {
		t.Errorf("single project: %q, %v", id, err)
	}
}

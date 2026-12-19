package toolwire

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type latestMise map[string]string

func (m latestMise) Latest(_ context.Context, tool string) (string, error) {
	if v, ok := m[tool]; ok {
		return v, nil
	}
	return "1.0.0", nil
}
func (m latestMise) Install(context.Context, string, string) error { return nil }
func (m latestMise) Where(_ context.Context, tool, v string) (string, error) {
	return "/mise/" + tool + "/" + v, nil
}

// test:toolwire-daemon-loop (D-537): the assembled daemon work, driven the way
// Serve drives it (Start, then Wait on shutdown): the watch moves the table to
// a newer release and the planner files ONE requirement for the project that
// follows and is behind; the project that does not follow, the undecided one
// and the one with nothing to change get none. Nothing in Start blocks.
func TestToolwireDaemonLoop(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	served := []string{"behind", "keep", "undecided", "current"}
	drafts := lifecycle.New(lifecycle.Deps{DB: stores.Work, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: t.TempDir(),
		L0Env:   func(string) validate.LocalEnv { return validate.LocalEnv{} },
		Names:   func() []string { return served },
		Resolve: func(id string) (string, bool) { return model.ProjectOf(id), true }})
	store := toolver.NewStore(stores.Global, clk)
	for _, tv := range [][2]string{{"go", "1.27.2"}, {"node", "26.1.0"}} {
		if err := store.Set(tv[0], tv[1]); err != nil {
			t.Fatal(err)
		}
	}
	for p, f := range map[string]bool{"behind": true, "keep": false, "current": true} {
		if err := store.SetFollow(p, f); err != nil {
			t.Fatal(err)
		}
	}
	mise := map[string]string{
		"behind":    "[tools]\ngo = \"1.27.2\"\n",
		"keep":      "[tools]\ngo = \"1.27.2\"\n",
		"undecided": "[tools]\ngo = \"1.27.2\"\n",
		"current":   "[tools]\ngo = \"1.28.0\"\n",
	}
	var notes []string
	runner, views := Assemble(Deps{
		Clock: clk, Global: stores.Global, Work: stores.Work, Home: t.TempDir(),
		Mise:     latestMise{"go": "1.28.0", "node": "26.1.0"},
		Projects: func() []string { return served },
		ReadMise: func(_ context.Context, p string) ([]byte, bool, error) {
			s, ok := mise[p]
			return []byte(s), ok, nil
		},
		Submit: drafts.SubmitProgram,
		Note:   func(_ context.Context, s string) error { notes = append(notes, s); return nil },
	})
	runner.Start(context.Background())
	runner.Wait()

	if v, _ := store.Get("go"); v != "1.28.0" {
		t.Errorf("watch did not move the table: go = %q", v)
	}
	count := func(p string) (n int) {
		err := stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT count(*) FROM requirements WHERE substr(id,1,?) = ?`, len(p)+3, "R-"+p+"-").Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for p, want := range map[string]int{"behind": 1, "keep": 0, "undecided": 0, "current": 0} {
		if got := count(p); got != want {
			t.Errorf("%s has %d requirements, want %d", p, got, want)
		}
	}
	if line := views.StatusLine(); strings.Contains(line, "失败：") || strings.Contains(line, "从未") {
		t.Errorf("status line after a clean run: %q", line)
	}
	// the undecided project was asked once, not decided
	if _, decided, _ := store.Following("undecided"); decided {
		t.Error("an undecided project was decided without an answer")
	}
}

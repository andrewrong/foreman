package toolwire

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// fakeMise is a fake mise: Latest per tool (1.0.0 when not named) and every
// Install call kept.
type fakeMise struct {
	latest   map[string]string
	mu       *sync.Mutex
	installs *[]string
}

func newFakeMise(latest map[string]string) fakeMise {
	return fakeMise{latest: latest, mu: &sync.Mutex{}, installs: new([]string)}
}

func (m fakeMise) Latest(_ context.Context, tool string) (string, error) {
	if v, ok := m.latest[tool]; ok {
		return v, nil
	}
	return "1.0.0", nil
}

func (m fakeMise) Install(_ context.Context, tool, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	*m.installs = append(*m.installs, tool+"@"+v)
	return nil
}

func (m fakeMise) Where(_ context.Context, tool, v string) (string, error) {
	return "/mise/" + tool + "/" + v, nil
}

func (m fakeMise) installed() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(*m.installs)
}

func rowCount(t *testing.T, db *sqlite.DB, table string) (n int) {
	t.Helper()
	err := db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func openStores(t *testing.T, clk clock.Clock) *sqlite.Stores {
	t.Helper()
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return stores
}

// test:toolwire-daemon-loop (D-559): the assembled daemon work, driven the way
// Serve drives it (Start, then Wait on shutdown). A new upstream release lands
// as ONE available record; the locked versions do not move, nothing is
// installed, and the work DB (requirements, pull requests) stays empty: a
// project behind the table is left alone.
func TestToolwireDaemonLoop(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	stores := openStores(t, clk)
	store := toolver.NewStore(stores.Global, clk)
	for _, tool := range toolver.Tools() {
		if err := store.Set(tool, "1.0.0"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tv := range [][2]string{{"go", "1.27.2"}, {"node", "26.1.0"}} {
		if err := store.Set(tv[0], tv[1]); err != nil {
			t.Fatal(err)
		}
	}
	fm := newFakeMise(map[string]string{"go": "1.28.0", "node": "26.1.0"})
	runner, views := Assemble(Deps{
		Clock: clk, Global: stores.Global, Home: t.TempDir(),
		Mise: fm,
		Note: func(context.Context, string) error { return nil },
	})
	runner.Start(context.Background())
	runner.Wait()

	if v, _ := store.Get("go"); v != "1.27.2" {
		t.Errorf("locked go = %q, want unchanged 1.27.2", v)
	}
	if a, ok, _ := store.Available("go"); !ok || a.Version != "1.28.0" || !a.FirstSeen.Equal(clk.Now()) {
		t.Errorf("available go = %+v ok %v, want 1.28.0 first seen now", a, ok)
	}
	if _, ok, _ := store.Available("node"); ok {
		t.Error("node is current but has an available record")
	}
	if got := fm.installed(); len(got) != 0 {
		t.Errorf("installs %v, want none", got)
	}
	for _, table := range []string{"requirements", "pull_requests"} {
		if n := rowCount(t, stores.Work, table); n != 0 {
			t.Errorf("%s has %d rows, want none: a project behind the table is left alone", table, n)
		}
	}
	if line := views.StatusLine(); strings.Contains(line, "失败：") || strings.Contains(line, "从未") {
		t.Errorf("status line after a clean run: %q", line)
	}
}

// test:toolwire-fresh-machine-installs-locked (D-559): with no locked version
// (a fresh machine) the daemon work still installs the latest release and locks
// it; that is the one install the daemon makes on its own.
func TestToolwireFreshMachineInstallsLocked(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	stores := openStores(t, clk)
	fm := newFakeMise(map[string]string{"go": "1.28.0"})
	runner, _ := Assemble(Deps{
		Clock: clk, Global: stores.Global, Home: t.TempDir(), Mise: fm,
		Note: func(context.Context, string) error { return nil },
	})
	runner.Start(context.Background())
	runner.Wait()
	store := toolver.NewStore(stores.Global, clk)
	if v, _ := store.Get("go"); v != "1.28.0" {
		t.Errorf("locked go = %q, want 1.28.0", v)
	}
	if !slices.Contains(fm.installed(), "go@1.28.0") {
		t.Errorf("installs %v lack go@1.28.0", fm.installed())
	}
	if _, ok, _ := store.Available("go"); ok {
		t.Error("the version just locked is shown as available")
	}
}

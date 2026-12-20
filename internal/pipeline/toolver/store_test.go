package toolver

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func openStore(t *testing.T, clk clock.Clock) *Store {
	t.Helper()
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return NewStore(stores.Global, clk)
}

// test:toolver-store-roundtrip (D-535): the table keeps tool -> version, the
// version it replaced and when it was last seen; an unknown tool is refused.
func TestToolverStoreRoundtrip(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	s := openStore(t, clk)
	if v, err := s.Get("go"); err != nil || v != "" {
		t.Fatalf("Get on an empty table = %q, %v; want empty", v, err)
	}
	if err := s.Set("go", "1.27.1"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if err := s.Set("go", "1.27.2"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if err := s.Set("node", "26.1.0"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if err := s.Set("go", "1.27.2"); err != nil { // seen again, unchanged: prev stays
		t.Fatal(err)
	}
	if v, _ := s.Get("go"); v != "1.27.2" {
		t.Fatalf("Get(go) = %q", v)
	}
	rows, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Tool != "go" || rows[1].Tool != "node" {
		t.Fatalf("List = %+v, want go then node", rows)
	}
	g := rows[0]
	if g.Version != "1.27.2" || g.Prev != "1.27.1" || !g.Seen.Equal(time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("go row = %+v", g)
	}
	if err := s.Set("cobol", "1"); err == nil {
		t.Fatal("Set of a tool outside the table's list must fail")
	}
	if err := s.Set("go", ""); err == nil {
		t.Fatal("Set with an empty version must fail")
	}
}

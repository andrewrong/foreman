package toolver

import (
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:toolver-available-record (D-559): a newer upstream release is kept next
// to the locked version with the time it was first seen. The same version again
// changes nothing (no duplicate, first-seen kept); a newer one replaces it; the
// locked version reaching it, or a clear, removes it; the locked version itself
// is never touched.
func TestToolverAvailableRecord(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	clk := clock.NewFake(t0)
	s := openStore(t, clk)
	if err := s.Set("go", "1.27.5"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Available("go"); err != nil || ok {
		t.Fatalf("Available before any release = ok %v err %v; want none", ok, err)
	}
	if err := s.NoteAvailable("go", "1.27.8"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(6 * time.Hour)
	if err := s.NoteAvailable("go", "1.27.8"); err != nil {
		t.Fatal(err)
	}
	a, ok, err := s.Available("go")
	if err != nil || !ok || a.Version != "1.27.8" || !a.FirstSeen.Equal(t0) {
		t.Fatalf("after the same release twice = %+v ok %v err %v; want 1.27.8 first seen %s", a, ok, err, t0)
	}
	clk.Advance(6 * time.Hour)
	if err := s.NoteAvailable("go", "1.27.9"); err != nil {
		t.Fatal(err)
	}
	a, _, _ = s.Available("go")
	if a.Version != "1.27.9" || !a.FirstSeen.Equal(t0.Add(12*time.Hour)) {
		t.Fatalf("a newer release = %+v; want 1.27.9 first seen at its own time", a)
	}
	if v, _ := s.Get("go"); v != "1.27.5" {
		t.Fatalf("locked version = %q, want unchanged 1.27.5", v)
	}
	if err := s.Set("go", "1.27.6"); err != nil { // below the available one: it stays available
		t.Fatal(err)
	}
	if _, ok, _ := s.Available("go"); !ok {
		t.Fatal("locking a version below the available one removed it")
	}
	if err := s.Set("go", "1.27.9"); err != nil { // the locked version reaches it
		t.Fatal(err)
	}
	if _, ok, _ := s.Available("go"); ok {
		t.Fatal("the available version is still shown after the locked version reached it")
	}
	if err := s.NoteAvailable("node", "26.2.0"); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearAvailable("node"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Available("node"); ok {
		t.Fatal("ClearAvailable left the record")
	}
	if err := s.NoteAvailable("cobol", "1"); err == nil {
		t.Fatal("a tool outside the table's list must be refused")
	}
	if err := s.NoteAvailable("go", "bad version"); err == nil {
		t.Fatal("a bad version must be refused")
	}
}

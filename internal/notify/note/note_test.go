package note

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func newStore(t *testing.T) (Store, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return Store{DB: stores.Work, Clock: clk}, clk
}

// test:main-note-store (D-378)
func TestMainNoteStore(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	id1, err := s.Add(ctx, "optdesk", "foreman status hangs when the daemon restarts")
	if err != nil || id1 != 1 {
		t.Fatalf("first note: id %d, %v", id1, err)
	}
	clk.Advance(time.Hour)
	id2, err := s.Add(ctx, "owner-main", "second")
	if err != nil || id2 != 2 {
		t.Fatalf("second note: id %d, %v", id2, err)
	}
	// What is stored is what main will read: who, when, what.
	var from, text, status, ts string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT from_window, text, status, ts FROM main_notes WHERE id = ?`, id1).Scan(&from, &text, &status, &ts)
	}); err != nil {
		t.Fatal(err)
	}
	if from != "optdesk" || text != "foreman status hangs when the daemon restarts" || status != "open" || !strings.HasPrefix(ts, "2026-12-11T09:30:00") {
		t.Errorf("row: from %q text %q status %q ts %q", from, text, status, ts)
	}
	open, err := s.Open(ctx)
	if err != nil || len(open) != 2 || open[0].ID != 1 || open[1].From != "owner-main" || !open[1].TS.Equal(clk.Now()) {
		t.Fatalf("open: %+v, %v", open, err)
	}
	// Done hides it, and only it.
	if err := s.Done(ctx, id1); err != nil {
		t.Fatal(err)
	}
	open, _ = s.Open(ctx)
	if len(open) != 1 || open[0].ID != 2 {
		t.Errorf("open after done: %+v", open)
	}
	if err := s.Done(ctx, id1); !errors.Is(err, ErrDone) {
		t.Errorf("done twice: %v", err)
	}
	if err := s.Done(ctx, 99); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown id: %v", err)
	}
	if _, err := s.Add(ctx, "optdesk", "  \n"); err == nil {
		t.Error("an empty note was stored")
	}
	if _, err := s.Add(ctx, "optdesk", strings.Repeat("x", MaxText+1)); err == nil {
		t.Error("an over-long note was stored")
	}
}

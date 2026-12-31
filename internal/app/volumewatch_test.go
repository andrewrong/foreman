package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:volume-loss-holds-dispatch-and-resumes (D-542 1, 3, 4): through the real
// run watch, a refusal the daemon's own probe confirms holds the scheduler's
// dispatch until the periodic probe sees access twice in a row.
func TestVolumeLossHoldsDispatchAndResumes(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 12, 20, 9, 49, 45, 0, time.UTC))
	home := t.TempDir()
	a := &App{breaker: failure.NewBreaker(nil, clk, nil, "v", "c")}
	cfg := Config{Home: home, Clock: clk}
	w := a.runWatch(cfg)
	if w.VolumeEnd == nil || w.VolumeText == nil {
		t.Fatal("the run watch has no volume check")
	}
	denied := true
	a.volume.Probe = func(string) error {
		if denied {
			return &os.PathError{Op: "open", Path: home, Err: syscall.EPERM}
		}
		return nil
	}
	a.volume.Evidence = nil
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "stdout.log"), []byte("{\"result\":\"cat: "+home+"/x.go: Operation not permitted\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.VolumeEnd(context.Background(), runDir); !ok {
		t.Fatal("a refusal confirmed by the daemon's own probe was not volume loss")
	}
	held := a.holdSessions(cfg)
	if !held() {
		t.Fatal("dispatch is not held while the volume is lost")
	}
	denied = false
	for i := 0; i < 2; i++ {
		clk.Advance(time.Minute)
		a.volume.Tick(context.Background())
	}
	if held() {
		t.Fatal("dispatch still held after access came back")
	}
}

// test:volume-note-reaches-main-window (D-542 5): a loss that does not heal
// leaves one main_notes note from foreman, and nothing goes to Telegram.
func TestVolumeNoteReachesMainWindow(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 12, 20, 9, 49, 45, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	a := &App{Stores: stores}
	a.runWatch(Config{Home: t.TempDir(), Clock: clk})
	a.volume.Probe = func(string) error { return syscall.EPERM }
	a.volume.Evidence = nil
	a.volume.Confirm(context.Background(), "", "read")
	clk.Advance(time.Hour)
	a.volume.Tick(context.Background())
	a.volume.Wait()
	var from, text string
	if err := stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT from_window, text FROM main_notes`).Scan(&from, &text)
	}); err != nil {
		t.Fatalf("no main note: %v", err)
	}
	if from != "foreman" || !strings.Contains(text, "外接卷") {
		t.Fatalf("note = %q from %q", text, from)
	}
}

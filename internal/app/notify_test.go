package app

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/notifywire/chattest"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func notifyApp(t *testing.T, start time.Time) (*App, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(start)
	s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &App{Stores: s, Engine: state.NewEngine(clk, state.Config{})}, clk
}

// The requirements and asks of the daemon tests are chattest's, on the app's
// work database.
func submittedReq(id string) model.Requirement { return chattest.SubmittedReq(id) }

func bpAsk(t *testing.T, a *App, clk *clock.Fake, id string) (string, *bpapply.Blueprint) {
	t.Helper()
	return chattest.BPAsk(t, a.Stores.Work, clk, id)
}

func bpState(t *testing.T, a *App, id string) string {
	t.Helper()
	return chattest.BPState(t, a.Stores.Work, id)
}

func TestNotifyOffLines(t *testing.T) {
	t.Parallel()
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	home := t.TempDir()
	cfg := Config{Home: home, Clock: clk, SecretsDir: t.TempDir()}
	run, c, err := a.SetupNotify(cfg)
	if err != nil || run != nil || !strings.Contains(c.String(), "off: no chat_id") {
		t.Fatalf("no notify.toml: %v %v %v", run, c, err)
	}
	cfg.Notify.ChatID = 5
	run, c, err = a.SetupNotify(cfg)
	if err != nil || run != nil || !strings.Contains(c.String(), "off: no foreman.telegram.token") {
		t.Fatalf("no token file: %v %v %v", run, c, err)
	}
	run.Start(context.Background())() // a nil run is a no-op
}

// mustColumn returns the first column of every row of q, in order.
func mustColumn[T any](t *testing.T, db *sqlite.DB, q string, args ...any) (out []T) {
	t.Helper()
	err := db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v T
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustExec(t *testing.T, db *sqlite.DB, q string, args ...any) {
	t.Helper()
	chattest.Exec(t, db, q, args...)
}

func mustScan(t *testing.T, db *sqlite.DB, q string, args []any, dest ...any) {
	t.Helper()
	chattest.Scan(t, db, q, args, dest...)
}

func mustInsertReq(t *testing.T, db *sqlite.DB, req model.Requirement) {
	t.Helper()
	chattest.InsertReq(t, db, req)
}

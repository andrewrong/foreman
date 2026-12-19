package sched

import (
	"context"
	"database/sql"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:run-running-at (D-541): a check Run stays pending while it waits for a
// slot; the moment its L0 starts is stored, so the time report can split
// waiting from running.
func TestRunRunningAt(t *testing.T) {
	stage := &resultCheck{ev: model.Event{Name: model.EventCheckPass}}
	s, _, _, queued, exec := checkEnv(t, stage)
	running := func() (v string) {
		if err := s.d.DB.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT coalesce(running_at, '') FROM runs WHERE id = 'c1'`).Scan(&v)
		}); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := running(); got != "" {
		t.Fatalf("pending run has running_at %q", got)
	}
	if _, err := exec(); err != nil {
		t.Fatal(err)
	}
	if got := running(); got == "" {
		t.Fatal("the L0 started but running_at is empty")
	}
	finish(queued)
}

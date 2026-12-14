package app

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

const manualServices = `
[services.math_trainer]
way = "docker"
repo = "andrewrong/math_trainer"
deploy = "owner"
`

// stallTexts returns the owner notices (kind outcome_stall) and the number of
// main-window notes the stall tick has produced.
func stallTexts(t *testing.T, r *liveRig) (owner []string, mainNotes int) {
	t.Helper()
	err := r.app.Stores.Work.Read(t.Context(), func(tx *sql.Tx) error {
		rs, err := tx.Query(`SELECT message FROM notify_queue WHERE kind = 'outcome_stall' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var m string
			if err := rs.Scan(&m); err != nil {
				return err
			}
			owner = append(owner, m)
		}
		if err := rs.Err(); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT count(*) FROM main_notes`).Scan(&mainNotes)
	})
	if err != nil {
		t.Fatal(err)
	}
	return owner, mainNotes
}

func stallCfg(r *liveRig) Config {
	cfg := r.cfg
	cfg.Notify.StallAfter, cfg.Notify.StallRemindAfter = schema.Duration(time.Hour), schema.Duration(12*time.Hour)
	return cfg
}

func TestStallManualDeployMergeNoticeGoesToOwnerOnly(t *testing.T) {
	r := newLiveRig(t, manualServices)
	r.merged("R-math-trainer-1", "math-trainer", "abc", "cmd/x.go")
	cfg := stallCfg(r)
	r.cfg.Clock.(interface{ Advance(time.Duration) }).Advance(24 * time.Hour)
	r.app.tickStalls(t.Context(), cfg)
	r.app.tickStalls(t.Context(), cfg) // once
	owner, notes := stallTexts(t, r)
	if notes != 0 || len(owner) != 1 || !strings.Contains(owner[0], "R-math-trainer-1") || !strings.Contains(owner[0], "math_trainer") || !strings.Contains(owner[0], "手动部署") {
		t.Fatalf("owner notices %q, main notes %d", owner, notes)
	}
}

func TestStallAutoDeployMergeNoticeStaysWithMain(t *testing.T) {
	r := newLiveRig(t, mathServices)
	r.merged("R-math-trainer-1", "math-trainer", "abc", "cmd/x.go")
	cfg := stallCfg(r)
	r.cfg.Clock.(interface{ Advance(time.Duration) }).Advance(24 * time.Hour)
	r.app.tickStalls(t.Context(), cfg)
	owner, notes := stallTexts(t, r)
	if notes != 1 || len(owner) != 0 {
		t.Fatalf("owner notices %q, main notes %d", owner, notes)
	}
}

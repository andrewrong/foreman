package notice

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

// stallWorld runs the resident loop over a project p whose repo is served by
// one service with the given deploy mode, with a requirement merged two hours
// ago whose commit is not running. It returns the owner notices
// (kind outcome_stall) and the main-window notes after the loop's stall tick, and
// the fake main window (open) the daemon was given.
func stallWorld(t *testing.T, deploy string) (owner []string, mainNotes int, win *FakeMainWindow) {
	t.Helper()
	return stallWorldWindow(t, deploy, nil)
}

// stallWorldWindow is stallWorld with a deploy window the service has: window
// gets the clock's now and returns the toml lines of the window (UTC).
func stallWorldWindow(t *testing.T, deploy string, window func(now time.Time) string, skip ...time.Duration) (owner []string, mainNotes int, win *FakeMainWindow) {
	t.Helper()
	s := NewScenarioSeeded(t, NoSeed)
	for _, d := range skip {
		s.Clk.Advance(d)
	}
	cfgDir := filepath.Join(s.Cfg.Home, "config")
	toml := "[services.widgets]\nway = \"docker\"\nrepo = \"" + s.Cfg.Repo.String() + "\"\ndeploy = \"" + deploy + "\"\n"
	if window != nil {
		toml += window(s.Clk.Now())
	}
	testkit.WriteFile(t, filepath.Join(cfgDir, "services.toml"), toml)
	s.Cfg.Notify.StallAfter, s.Cfg.Notify.StallRemindAfter = schema.Duration(time.Hour), schema.Duration(12*time.Hour)
	merged := s.Clk.Now().Add(-2 * time.Hour).UTC().Format("2006-01-02T15:04:05.000000000Z")
	SeedReq(t, s.App, s.Clk, "R-p-9")
	err := s.App.Stores.Work.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES ('R-p-9', 'p', ?, 'sha-9', '["cmd/x.go"]')`, merged)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sv := Serve(t, s.App, s.Cfg, s.Clk, 10*time.Minute, nil)
	<-sv.Ticks
	sv.Step(10 * time.Minute) // a second tick: the notice is told once
	sv.Stop()
	err = s.App.Stores.Work.Read(t.Context(), func(tx *sql.Tx) error {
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
		// The fixture's own L0 fails, which leaves its D-682 note: not a stall notice.
		return tx.QueryRow(`SELECT count(*) FROM main_notes WHERE text NOT LIKE '%主干上有测试失败%'`).Scan(&mainNotes)
	})
	if err != nil {
		t.Fatal(err)
	}
	return owner, mainNotes, s.F.Main
}

func TestStallManualDeployMergeNoticeGoesToOwnerOnly(t *testing.T) {
	t.Parallel()
	owner, notes, _ := stallWorld(t, "owner")
	if notes != 0 || len(owner) != 1 || !strings.Contains(owner[0], "R-p-9") || !strings.Contains(owner[0], "widgets") || !strings.Contains(owner[0], "手动部署") {
		t.Fatalf("owner notices %q, main notes %d", owner, notes)
	}
}

func TestStallAutoDeployMergeNoticeStaysWithMain(t *testing.T) {
	t.Parallel()
	owner, notes, win := stallWorld(t, "auto")
	if mail, wakes := win.Seen(); notes != 1 || len(owner) != 0 || len(mail) != 1 || !strings.Contains(mail[0], "R-p-9") || wakes != 1 {
		t.Fatalf("owner notices %q, main notes %d, main window got %q and %d wakes", owner, notes, mail, wakes)
	}
}

// hhmm is the deploy_window clock text of t.
func hhmm(t time.Time) string { return t.UTC().Format("15:04") }

// The merge sits outside the service's deploy window: the keeper is deferring
// it on purpose, so neither the main window nor the owner is told (D-438).
func TestStallLiveWaitingForDeployWindowSendsNothing(t *testing.T) {
	t.Parallel()
	owner, notes, _ := stallWorldWindow(t, "auto", func(now time.Time) string {
		return "deploy_window = \"" + hhmm(now.Add(time.Hour)) + "-" + hhmm(now.Add(5*time.Hour)) + "\"\ndeploy_zone = \"UTC\"\n"
	})
	if notes != 0 || len(owner) != 0 {
		t.Fatalf("owner notices %q, main notes %d", owner, notes)
	}
}

// The window opened 30 minutes ago although the merge is two hours old: the
// grace (one hour) runs from the opening, so it has not passed yet.
func TestStallLiveGraceRunsFromWindowOpening(t *testing.T) {
	t.Parallel()
	owner, notes, _ := stallWorldWindow(t, "auto", func(now time.Time) string {
		return "deploy_window = \"" + hhmm(now.Add(-30*time.Minute)) + "-" + hhmm(now.Add(4*time.Hour)) + "\"\ndeploy_zone = \"UTC\"\n"
	})
	if notes != 0 || len(owner) != 0 {
		t.Fatalf("owner notices %q, main notes %d", owner, notes)
	}
}

// test:stall-live-grace-runs-from-weekend-opening (D-639): the harness starts
// on a Friday 08:00 UTC; on Saturday the daily window is still ahead and only
// the weekend one is open. The grace (one hour) runs from its opening at 00:00:
// half an hour later nothing is told, eight hours later the merge is.
func TestStallLiveGraceRunsFromWeekendOpening(t *testing.T) {
	t.Parallel()
	for skip, told := range map[time.Duration]int{16*time.Hour + 30*time.Minute: 0, 24 * time.Hour: 1} {
		owner, notes, _ := stallWorldWindow(t, "auto", func(now time.Time) string {
			return "deploy_window = \"" + hhmm(now.Add(time.Hour)) + "-" + hhmm(now.Add(5*time.Hour)) +
				"\"\ndeploy_zone = \"UTC\"\ndeploy_window_weekend = \"00:00-24:00\"\n"
		}, skip)
		if notes != told || len(owner) != 0 {
			t.Errorf("after %s: owner notices %q, main notes %d, want %d", skip, owner, notes, told)
		}
	}
}

package failure

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func (r *stallRig) handedOffStall() {
	r.req("R-demo-1", handedOff, "[]")
	r.ask("Q-demo-1", "R-demo-1", "需求已转人工接手：x", "蓝图状态机 hold_ci")
	r.s.AutoRetry = false
	r.clk.Advance(2 * time.Hour)
}

// A running requirement window gets its note pushed in, not left to be read at
// its next start, and the owner is not asked to relay it (D-428).
// test:stall-running-window-is-woken (D-428)
func TestStallRunningWindowIsWoken(t *testing.T) {
	r := newStallRig(t)
	r.running["demo"] = true
	r.handedOffStall()
	r.s.Tick(context.Background())
	if len(r.woken) != 1 || r.woken[0] != "demo" || len(r.left["demo"]) != 1 || len(r.owner) != 0 {
		t.Fatalf("woken %q, left %q, owner %q", r.woken, r.left, r.owner)
	}
}

// A window that cannot be woken falls back to the mailbox and an owner notice
// that names the window (D-428).
// test:stall-wake-failure-tells-owner (D-428)
func TestStallWakeFailureTellsOwner(t *testing.T) {
	r := newStallRig(t)
	r.running["demo"] = true
	r.wakeErr = errors.New("agent_blocked")
	r.handedOffStall()
	r.s.Tick(context.Background())
	if len(r.left["demo"]) != 1 || len(r.owner) != 1 || !strings.Contains(r.owner[0], "foreman window demo") || !strings.Contains(r.owner[0], "agent_blocked") {
		t.Fatalf("left %q, owner %q", r.left, r.owner)
	}
}

// The main window is pushed the same way when it runs; when it does not, the
// main note alone is its record, shown at its start (D-428).
// test:stall-running-main-window-is-pushed (D-428)
func TestStallRunningMainWindowIsPushed(t *testing.T) {
	r := newStallRig(t)
	r.req("R-demo-1", `{"state":"handed_off","fault":"x","signatures":["s"]}`, "[]")
	r.ask("Q-demo-1", "R-demo-1", "foreman 自身故障：keeper 丢了", "蓝图状态机 hold_review")
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.mainTxt) != 1 || len(r.noted) != 0 || len(r.woken) != 0 {
		t.Fatalf("main not running: note %q noted %q woken %q", r.mainTxt, r.noted, r.woken)
	}
	r.running["main"] = true
	err := r.st.Global.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM meta WHERE key LIKE 'stall_told/%'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	r.s.Tick(context.Background())
	if !strings.Contains(r.noted["main"], "keeper 丢了") || len(r.woken) != 1 || r.woken[0] != "main" {
		t.Fatalf("running main: noted %q woken %q", r.noted, r.woken)
	}
}

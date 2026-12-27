package meter

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// tierWorld is a work database with settable quota readings.
type tierWorld struct {
	t       *testing.T
	dir     string
	clk     *clock.Fake
	stores  *sqlite.Stores
	windows []ModelWindow
}

func newTierWorld(t *testing.T) *tierWorld {
	w := &tierWorld{t: t, dir: t.TempDir(), clk: clock.NewFake(t0())}
	w.open()
	t.Cleanup(func() { w.close() })
	return w
}

func (w *tierWorld) open() {
	s, err := sqlite.Open(context.Background(), w.dir, w.clk)
	if err != nil {
		w.t.Fatal(err)
	}
	w.stores = s
}

func (w *tierWorld) close() {
	if err := w.stores.Close(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *tierWorld) command(mode string) string {
	w.t.Helper()
	line, err := TierCommand(w.stores.Work, w.clk.Now, w.quota)(context.Background(), mode)
	if err != nil {
		w.t.Fatal(err)
	}
	return line
}

// launch starts a session now and returns the tier it got.
func (w *tierWorld) launch() (tier string) {
	w.t.Helper()
	tier = w.peek()
	if err := w.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		return TierStarted(context.Background(), tx, tier)
	}); err != nil {
		w.t.Fatal(err)
	}
	return tier
}

// readings sets a current 5h and 7d window: percent left and time to reset.
func (w *tierWorld) readings(left5 int64, reset5 time.Duration, left7 int64, reset7 time.Duration) {
	w.windows = []ModelWindow{win("5h", 100-left5, reset5, 0), win("7d", 100-left7, reset7, 0)}
}

func TestTierAuto(t *testing.T) {
	const h, d = time.Hour, 24 * time.Hour
	for name, c := range map[string]struct {
		change func(w *tierWorld)
		tier   string
		reason string
	}{
		"ample":         {func(*tierWorld) {}, TierHigh, "5h 剩余 90%，距重置还有 2h00m；7d 剩余 80%，距重置还有 3d0h"},
		"7d tight":      {func(w *tierWorld) { w.readings(90, 2*h, 20, 3*d) }, TierNormal, "7d 剩余 20%"},
		"behind clock":  {func(w *tierWorld) { w.readings(90, 2*h, 50, 6*d) }, TierNormal, "7d 剩余 50%"},
		"missing":       {func(w *tierWorld) { w.windows = w.windows[:1] }, TierNormal, "7d 额度读数缺失或过期"},
		"stale":         {func(w *tierWorld) { w.windows[0].MeasuredAt = t0().Add(-31 * time.Minute) }, TierNormal, "5h 额度读数缺失或过期"},
		"after reset":   {func(w *tierWorld) { w.windows[0].ResetsAt = t0() }, TierNormal, "5h 额度读数缺失或过期"},
		"rejected":      {func(w *tierWorld) { w.windows[0].Status = "rejected" }, TierNormal, "5h 剩余 0%"},
		"worst account": {func(w *tierWorld) { w.windows = append(w.windows, win("5h", 95, 2*h, 0)) }, TierNormal, "5h 剩余 5%"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newTierWorld(t)
			w.readings(90, 2*h, 80, 3*d)
			c.change(w)
			line := w.command("")
			want := map[string]string{TierHigh: "当前高配", TierNormal: "当前普通"}[c.tier]
			if got := w.launch(); got != c.tier || !strings.Contains(line, "模型档位：自动") || !strings.Contains(line, want) || !strings.Contains(line, c.reason) {
				t.Errorf("tier %s line %q, want %s with %q", got, line, c.tier, c.reason)
			}
		})
	}
}

// test:tier-auto-needs-every-account (D-651): with several accounts, one
// without a current reading means normal, and the line names each account that
// is in the way.
func TestTierAutoNeedsEveryAccount(t *testing.T) {
	const d = 24 * time.Hour
	other := func(window string, used int64, at time.Duration) ModelWindow {
		w := win(window, used, time.Hour, at)
		w.Account = "b"
		return w
	}
	for name, c := range map[string]struct {
		second []ModelWindow
		want   []string
	}{
		"one window stale":   {[]ModelWindow{other("5h", 10, -31*time.Minute), other("7d", 10, 0)}, []string{"账号 b 5h 额度读数缺失或过期"}},
		"one window missing": {[]ModelWindow{other("5h", 10, 0)}, []string{"账号 b 7d 额度读数缺失或过期"}},
		"both tight":         {[]ModelWindow{other("5h", 95, 0), other("7d", 90, 0)}, []string{"账号 b 5h 剩余 5%", "账号 b 7d 剩余 10%", "账号 default 5h 剩余 4%"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newTierWorld(t)
			w.readings(90, time.Hour, 80, 3*d)
			if name == "both tight" {
				w.readings(4, time.Hour, 80, 3*d)
			}
			w.windows = append(w.windows, c.second...)
			line := w.command("")
			if got := w.launch(); got != TierNormal {
				t.Errorf("tier %s, want normal (%s)", got, line)
			}
			for _, want := range c.want {
				if !strings.Contains(line, want) {
					t.Errorf("line %q does not name %q", line, want)
				}
			}
		})
	}
}

// test:tier-hysteresis-follows-started-sessions (D-651): only a session that
// started is remembered; asking for the tier is not.
func TestTierHysteresisFollowsStartedSessions(t *testing.T) {
	w := newTierWorld(t)
	w.readings(90, time.Hour, 80, 72*time.Hour)
	if got := w.peek(); got != TierHigh {
		t.Fatalf("ample: tier %s", got)
	}
	w.readings(25, time.Hour, 80, 72*time.Hour)
	if got := w.peek(); got != TierNormal {
		t.Errorf("between the thresholds with no session started: tier %s, want normal", got)
	}
}

// peek is the tier a run row is created with; no session started.
func (w *tierWorld) peek() (tier string) {
	w.t.Helper()
	at := TierNow(w.clk.Now, w.quota)
	if err := w.stores.Work.Write(context.Background(), func(tx *sql.Tx) (err error) {
		tier, err = at(context.Background(), tx)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return tier
}

// Between the two thresholds auto keeps what it chose at the last launch; an
// explicit choice forgets that.
func TestTierAutoHysteresis(t *testing.T) {
	const d = 24 * time.Hour
	w := newTierWorld(t)
	at := func(left int64) string {
		w.readings(left, time.Hour, 80, 3*d)
		return w.launch()
	}
	for i, step := range []struct {
		left int64
		tier string
	}{{25, TierNormal}, {90, TierHigh}, {25, TierHigh}, {15, TierHigh}, {14, TierNormal}, {25, TierNormal}, {30, TierHigh}} {
		if got := at(step.left); got != step.tier {
			t.Fatalf("step %d (%d%% left): tier %s, want %s", i, step.left, got, step.tier)
		}
	}
	w.command(ModeAuto)
	if got := at(25); got != TierNormal {
		t.Errorf("after an explicit auto: tier %s, want normal", got)
	}
}

func TestTierModeSurvivesRestart(t *testing.T) {
	w := newTierWorld(t)
	if got := w.command(ModeHigh); got != "模型档位：高配（手动设定）" {
		t.Fatalf("set: %q", got)
	}
	w.close()
	w.open()
	if got, line := w.launch(), w.command(""); got != TierHigh || line != "模型档位：高配（手动设定）" {
		t.Errorf("after restart: tier %s line %q", got, line)
	}
	if _, err := TierCommand(w.stores.Work, w.clk.Now, w.quota)(context.Background(), "turbo"); err == nil || !strings.Contains(err.Error(), "turbo") {
		t.Errorf("unknown mode: err %v", err)
	}
}

func (w *tierWorld) quota() []ModelWindow { return w.windows }

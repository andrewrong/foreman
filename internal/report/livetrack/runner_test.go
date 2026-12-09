package livetrack

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// runnerRig is a Runner over the rig's tracker whose Send records the texts.
type runnerRig struct {
	*rig
	run  *Runner
	sent []string
	fail bool // the next sends fail
	late []Stuck
}

func newRunnerRig(t *testing.T) *runnerRig {
	r := &runnerRig{rig: newRig(t)}
	r.run = &Runner{Tracker: r.tr, Alarm: 30 * time.Minute, StuckAfter: 24 * time.Hour,
		Send: func(_ context.Context, text string) error {
			if r.fail {
				return errors.New("telegram down")
			}
			r.sent = append(r.sent, text)
			return nil
		},
		Stuck: func(context.Context) ([]Stuck, error) { return r.late, nil }}
	return r
}

func (r *runnerRig) tick() error { return r.run.Tick(context.Background()) }

// TestLiveAlarmOnceAndRecovery: a requirement still not live 30 minutes after
// its merge is named in one alarm, never alarmed again, and one "now live"
// notice follows when it goes live (D-331 4).
func TestLiveAlarmOnceAndRecovery(t *testing.T) {
	r := newRunnerRig(t)
	r.merged("R-demo-1", "add the export button", "sha-1", "src/a.go")
	r.merged("R-demo-2", "fix the login redirect", "sha-2", "src/b.go")
	r.exec(`UPDATE requirements SET spec = json_set(spec, '$.goal', 'owners can export a report') WHERE id = 'R-demo-1'`)
	r.exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-demo-1', 12, 'foreman/x', 'merged')`)
	r.clk.Advance(10 * time.Minute)
	if err := r.tick(); err != nil || len(r.sent) != 0 {
		t.Fatalf("10 minutes after the merge: sent %q err %v", r.sent, err)
	}
	r.clk.Advance(21 * time.Minute)
	for i := 0; i < 2; i++ {
		if err := r.tick(); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.sent) != 1 {
		t.Fatalf("want one alarm over two ticks, got %q", r.sent)
	}
	for _, want := range []string{"已合并未上线", "30 分钟", "R-demo-1 「add the export button」〔目标：owners can export a report；PR #12〕", "R-demo-2 「fix the login redirect」"} {
		if !strings.Contains(r.sent[0], want) {
			t.Fatalf("alarm lacks %q:\n%s", want, r.sent[0])
		}
	}
	if _, err := r.tr.MarkLive(context.Background(), "demo", "deployed", []string{"deployed", "sha-1", "sha-2"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := r.tick(); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.sent) != 2 || !strings.Contains(r.sent[1], "已上线") || !strings.Contains(r.sent[1], "R-demo-1 「add the export button」〔目标：owners can export a report；PR #12〕") {
		t.Fatalf("want one recovery notice naming the requirements, got %q", r.sent)
	}
}

// TestLiveAlarmSendFailureRetried: a failed alarm or recovery send writes
// nothing, so the next tick sends it again and a later one does not (D-331 4).
func TestLiveAlarmSendFailureRetried(t *testing.T) {
	r := newRunnerRig(t)
	r.merged("R-demo-1", "add the export button", "sha-1", "src/a.go")
	r.clk.Advance(time.Hour)
	r.fail = true
	if err := r.tick(); err == nil || len(r.sent) != 0 {
		t.Fatalf("failed send: err %v sent %q", err, r.sent)
	}
	r.fail = false
	if err := r.tick(); err != nil || len(r.sent) != 1 || !strings.Contains(r.sent[0], "R-demo-1") {
		t.Fatalf("retry: err %v sent %q", err, r.sent)
	}
	if err := r.tick(); err != nil || len(r.sent) != 1 {
		t.Fatalf("after success: err %v sent %q", err, r.sent)
	}
	if _, err := r.tr.MarkLive(context.Background(), "demo", "d", []string{"d", "sha-1"}); err != nil {
		t.Fatal(err)
	}
	r.fail = true
	_ = r.tick()
	r.fail = false
	if err := r.tick(); err != nil || len(r.sent) != 2 || !strings.Contains(r.sent[1], "已上线") {
		t.Fatalf("recovery retry: err %v sent %q", err, r.sent)
	}
}

// TestLiveStuckEscalatesAfter24h: a stuck requirement reaches Telegram only
// once it has been stuck for stuck_after, once per stuck period, and a failed
// send is retried (D-331 6).
func TestLiveStuckEscalatesAfter24h(t *testing.T) {
	r := newRunnerRig(t)
	since := r.clk.Now()
	r.late = []Stuck{{ID: "R-demo-1", Title: "add the export button", Since: since}}
	r.clk.Advance(23 * time.Hour)
	if err := r.tick(); err != nil || len(r.sent) != 0 {
		t.Fatalf("23h: err %v sent %q", err, r.sent)
	}
	r.clk.Advance(2 * time.Hour)
	r.fail = true
	if err := r.tick(); err == nil || len(r.sent) != 0 {
		t.Fatalf("failed send: err %v sent %q", err, r.sent)
	}
	r.fail = false
	for i := 0; i < 2; i++ {
		if err := r.tick(); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.sent) != 1 {
		t.Fatalf("want one escalation, got %q", r.sent)
	}
	for _, want := range []string{"卡住", "24 小时", "R-demo-1 「add the export button」"} {
		if !strings.Contains(r.sent[0], want) {
			t.Fatalf("escalation lacks %q:\n%s", want, r.sent[0])
		}
	}
	r.late = []Stuck{{ID: "R-demo-1", Title: "add the export button", Since: r.clk.Now().Add(-26 * time.Hour)}}
	if err := r.tick(); err != nil || len(r.sent) != 2 {
		t.Fatalf("a new stuck period is a new notice: err %v sent %q", err, r.sent)
	}
}

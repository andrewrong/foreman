package wincap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What the check refuses is not sent, in the prompt or in the model name, and
// uses up no quota; a broker without a check sends nothing.
// test:window-cap-checks-the-prompt-first (D-711)
func TestWindowCapChecksThePromptFirst(t *testing.T) {
	r := newRig(t)
	for range 3 {
		if _, err := r.call("a-req", "agy", "BAD"); err == nil || !strings.Contains(err.Error(), "kind: token") {
			t.Fatalf("err = %v; want the check's refusal", err)
		}
	}
	if _, err := r.b.Call(context.Background(), Request{Window: "a-req", Capability: "agy", Arg: "BAD", Input: "ok"}); err == nil {
		t.Error("a refused model name was sent")
	}
	if len(r.ran) != 0 || r.last().Outcome != "blocked" {
		t.Errorf("ran %v, audit %+v", r.ran, r.last())
	}
	if _, err := r.call("a-req", "agy", "fine"); err != nil {
		t.Errorf("a clean prompt after refusals: %v", err)
	}
	r.b.Check = nil
	if _, err := r.call("a-req", "agy", "fine"); err == nil || len(r.ran) != 1 {
		t.Errorf("no check: %v, ran %v", err, r.ran)
	}
}

// Only two calls run at once; a third is refused, not queued, and a finished
// call frees its place.
// test:window-cap-limits-simultaneous-calls (D-711)
func TestWindowCapLimitsSimultaneousCalls(t *testing.T) {
	r := newRig(t)
	r.policy["alpha"] = Policy{Enabled: true, MaxInputBytes: 20, Timeout: time.Minute, PerHour: 10}
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.reply = func(context.Context, string, string) (string, error) {
		started <- struct{}{}
		<-release
		return "a", nil
	}
	for range 2 {
		go func() { _, _ = r.call("a-req", "agy", "q"); done <- struct{}{} }()
		<-started
	}
	if _, err := r.call("a-req", "agy", "q"); err == nil || !strings.Contains(err.Error(), "同时") {
		t.Errorf("third call: %v", err)
	}
	close(release)
	<-done
	<-done
	r.reply = func(context.Context, string, string) (string, error) { return "a", nil }
	if _, err := r.call("a-req", "agy", "q"); err != nil {
		t.Errorf("after the others ended: %v", err)
	}
}

// The daily count, and with it the hourly one, survives a restart; a count
// that cannot be read refuses the call.
// test:window-cap-daily-limit-survives-restart (D-711)
func TestWindowCapDailyLimitSurvivesRestart(t *testing.T) {
	usage := filepath.Join(t.TempDir(), "run", "window-cap.json")
	restart := func() *rig {
		r := newRig(t)
		r.policy["alpha"] = Policy{Enabled: true, MaxInputBytes: 20, Timeout: time.Minute, PerHour: 2, PerDay: 3}
		r.b.Usage = usage
		return r
	}
	r := restart()
	for range 2 {
		if _, err := r.call("a-req", "agy", "q"); err != nil {
			t.Fatal(err)
		}
	}
	r = restart()
	if _, err := r.call("a-req", "agy", "q"); err == nil || !strings.Contains(err.Error(), "每小时") {
		t.Fatalf("hourly after restart: %v", err)
	}
	r.clk.Advance(2 * time.Hour) // sync-advance: nothing waits, calls are synchronous
	if _, err := r.call("a-req", "agy", "q"); err != nil {
		t.Fatal(err)
	}
	r2 := restart()
	r2.clk.Advance(3 * time.Hour) // sync-advance
	if _, err := r2.call("a-req", "agy", "q"); err == nil || !strings.Contains(err.Error(), "每天") || r2.last().Outcome != "daily_limited" {
		t.Errorf("fourth call of the day: %v, %+v", err, r2.last())
	}
	r2.clk.Advance(24 * time.Hour) // sync-advance
	if _, err := r2.call("a-req", "agy", "q"); err != nil {
		t.Errorf("the next day: %v", err)
	}
	os.WriteFile(usage, []byte("{broken"), 0o600)
	if _, err := restart().call("a-req", "agy", "q"); err == nil {
		t.Error("an unreadable count let a call through")
	}
}

// A count file holding anything that is not a record of calls, null included,
// refuses; nothing is sent.
// test:window-cap-refuses-bad-usage-file (D-711)
func TestWindowCapRefusesBadUsageFile(t *testing.T) {
	for _, body := range []string{"null", "[]", "not json"} {
		r := newRig(t)
		r.b.Usage = filepath.Join(t.TempDir(), "usage.json")
		if err := os.WriteFile(r.b.Usage, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.call("a-req", "agy", "fine"); err == nil || !strings.Contains(err.Error(), "没有发送") || len(r.ran) != 0 {
			t.Errorf("%s: %v, ran %v", body, err, r.ran)
		}
	}
}

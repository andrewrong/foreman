package wincap

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

type rig struct {
	t      *testing.T
	clk    *clock.Fake
	policy map[string]Policy // by project
	ran    []string          // inputs the capability saw
	audit  []Record
	reply  func(ctx context.Context, arg, input string) (string, error)
	b      *Broker
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, clk: clock.NewFake(time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)),
		policy: map[string]Policy{"alpha": {Enabled: true, MaxInputBytes: 20, Timeout: time.Minute, PerHour: 2}, "beta": {}}}
	r.reply = func(_ context.Context, arg, input string) (string, error) { return "answer:" + arg + ":" + input, nil }
	var mu sync.Mutex
	r.b = &Broker{
		Clock: r.clk,
		Check: func(_, _, text string) error {
			if strings.Contains(text, "BAD") {
				return errors.New("kind: token")
			}
			return nil
		},
		Project: func(w string) (string, error) {
			switch w {
			case "a-req":
				return "alpha", nil
			case "b-req":
				return "beta", nil
			}
			return "", errors.New("没有窗口 " + w)
		},
		Policy: func(project, _ string) (Policy, bool) { p, ok := r.policy[project]; return p, ok },
		Caps: map[string]Run{"agy": func(ctx context.Context, arg, input string) (string, error) {
			mu.Lock()
			r.ran = append(r.ran, input)
			mu.Unlock()
			return r.reply(ctx, arg, input)
		}},
		Audit: func(rec Record) { mu.Lock(); r.audit = append(r.audit, rec); mu.Unlock() },
	}
	return r
}

func (r *rig) call(w, c, input string) (string, error) {
	return r.b.Call(context.Background(), Request{Window: w, Capability: c, Input: input, Arg: "m1"})
}

func (r *rig) last() Record { return r.audit[len(r.audit)-1] }

// A project that did not switch the capability on gets a refusal that names the
// owner's action, and the capability never runs.
// test:window-cap-refuses-when-disabled (D-426)
func TestWindowCapRefusesWhenDisabled(t *testing.T) {
	r := newRig(t)
	_, err := r.call("b-req", "agy", "hi")
	if err == nil || !strings.Contains(err.Error(), "agy_enabled") {
		t.Fatalf("err = %v; want a refusal naming agy_enabled", err)
	}
	if len(r.ran) != 0 || r.last().Outcome != "disabled" || r.last().Project != "beta" {
		t.Errorf("ran %v, audit %+v", r.ran, r.last())
	}
	// The other project, with its own policy, still works.
	if got, err := r.call("a-req", "agy", "hi"); err != nil || got != "answer:m1:hi" {
		t.Errorf("enabled project: %q, %v", got, err)
	}
}

// test:window-cap-refuses-oversize-prompt (D-426)
func TestWindowCapRefusesOversizePrompt(t *testing.T) {
	r := newRig(t)
	if _, err := r.call("a-req", "agy", strings.Repeat("x", 21)); err == nil || !strings.Contains(err.Error(), "agy_max_prompt_bytes") {
		t.Fatalf("err = %v; want a size refusal naming the key", err)
	}
	if len(r.ran) != 0 || r.last().Outcome != "too_large" || r.last().InputBytes != 21 {
		t.Errorf("ran %v, audit %+v", r.ran, r.last())
	}
	if _, err := r.call("a-req", "agy", strings.Repeat("x", 20)); err != nil {
		t.Errorf("a prompt at the limit: %v", err)
	}
}

// The limit counts executed calls per project in a sliding hour; refusals and
// other projects do not use it up.
// test:window-cap-rate-limits-per-project (D-426)
func TestWindowCapRateLimitsPerProject(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 2; i++ {
		if _, err := r.call("a-req", "agy", "q"); err != nil {
			t.Fatal(err)
		}
		r.clk.Advance(10 * time.Minute) // sync-advance: nothing waits, calls are synchronous
	}
	if _, err := r.call("a-req", "agy", "q"); err == nil || !strings.Contains(err.Error(), "agy_per_hour") {
		t.Fatalf("third call: %v; want a rate refusal", err)
	}
	if r.last().Outcome != "rate_limited" || len(r.ran) != 2 {
		t.Errorf("audit %+v, ran %d", r.last(), len(r.ran))
	}
	r.clk.Advance(41 * time.Minute) // sync-advance: nothing waits; the first call is now 61 minutes old
	if _, err := r.call("a-req", "agy", "q"); err != nil {
		t.Errorf("after the first call left the hour: %v", err)
	}
	if _, err := r.call("a-req", "agy", "q"); err == nil {
		t.Error("the window slid by one call, not by two")
	}
}

// A capability that outlives the project's time limit is cancelled and the
// outcome is timeout.
// test:window-cap-timeout-kills-capability (D-426)
func TestWindowCapTimeoutKillsCapability(t *testing.T) {
	r := newRig(t)
	started := make(chan struct{})
	r.reply = func(ctx context.Context, _, _ string) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	done := make(chan error)
	go func() { _, err := r.call("a-req", "agy", "slow"); done <- err }()
	<-started
	r.clk.BlockUntil(1)
	r.clk.Advance(time.Minute)
	err := <-done
	if err == nil || !strings.Contains(err.Error(), "agy_timeout") {
		t.Fatalf("err = %v; want a timeout naming agy_timeout", err)
	}
	if r.last().Outcome != "timeout" {
		t.Errorf("audit %+v", r.last())
	}
}

// The audit record has sizes, duration and outcome and none of the text.
// test:window-cap-audit-has-no-prompt-text (D-426)
func TestWindowCapAuditHasNoPromptText(t *testing.T) {
	r := newRig(t)
	r.reply = func(_ context.Context, _, input string) (string, error) {
		r.clk.Advance(1500 * time.Millisecond) // sync-advance: inside the call, this is its duration
		return "reply-body-xyz", nil
	}
	if _, err := r.call("a-req", "agy", "prompt-body-abc"); err != nil {
		t.Fatal(err)
	}
	rec := r.last()
	if rec.Window != "a-req" || rec.Project != "alpha" || rec.Capability != "agy" || rec.Outcome != "ok" ||
		rec.InputBytes != 15 || rec.OutputBytes != 14 || rec.Duration != 1500*time.Millisecond {
		t.Errorf("record %+v", rec)
	}
	if s := rec.String(); strings.Contains(s, "prompt-body") || strings.Contains(s, "reply-body") || !strings.Contains(s, "input_bytes=15") {
		t.Errorf("record text %q", s)
	}
	// A failing capability is an error outcome.
	r.reply = func(context.Context, string, string) (string, error) { return "", errors.New("boom") }
	if _, err := r.call("a-req", "agy", "q"); err == nil || r.last().Outcome != "error" {
		t.Errorf("err %v, audit %+v", err, r.last())
	}
}

// test:window-cap-unknown-window-and-capability (D-426)
func TestWindowCapUnknownWindowAndCapability(t *testing.T) {
	r := newRig(t)
	if _, err := r.call("ghost", "agy", "q"); err == nil || r.last().Outcome != "unknown_window" {
		t.Errorf("unknown window: %v, %+v", err, r.audit)
	}
	if _, err := r.call("a-req", "shell", "q"); err == nil || r.last().Outcome != "unknown_capability" {
		t.Errorf("unknown capability: %v, %+v", err, r.last())
	}
	if len(r.ran) != 0 {
		t.Errorf("capability ran: %v", r.ran)
	}
}

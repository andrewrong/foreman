package recover

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:admission-owner-findings-told-once-across-restart (D-414): the items
// only the owner can settle go to the development window once per distinct set,
// and a restarted daemon (a fresh Onboarding over the same database) does not
// tell the same set again.
func TestAdmissionOwnerFindingsToldOnceAcrossRestart(t *testing.T) {
	clk := clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC))
	o := admissionDB(t, clk)
	tgt := bTarget(t, cleanFiles(), "w")
	tgt.TokenProbe = func(context.Context) error { return errors.New("403 forbidden") }
	var told []string
	tgt.NotifyMain = func(_ context.Context, text string) { told = append(told, text) }
	check(t, o, tgt)
	check(t, o, tgt)
	if len(told) != 1 {
		t.Fatalf("told %d times in one run, want once: %q", len(told), told)
	}
	restarted := &Onboarding{DB: o.DB, Clock: clk}
	check(t, restarted, tgt)
	if len(told) != 1 {
		t.Errorf("a restarted daemon told the same set again: %q", told)
	}
}

package onboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Broken word lists hold every project at once, are told once for all of them,
// and the projects go on by themselves after the repair (D-708).
func TestOnboardBrokenListsHoldAndTellOnce(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC))
	o := admissionDB(t, clk)
	var broken error
	var told, owner []string
	one := bTarget(t, cleanFiles(), "w")
	one.NotifyOwner = func(_ context.Context, _, text string) { owner = append(owner, text) }
	one.Lists = func() error { return broken }
	one.NotifyMain = func(_ context.Context, text string) {
		if strings.Contains(text, "词表") {
			told = append(told, text)
		}
	}
	two := one
	two.Project = one.Project + "2"
	both := func(served bool, when string) {
		t.Helper()
		for _, p := range []string{one.Project, two.Project} {
			if o.Served(p) != served {
				t.Errorf("%s: %s served %v: %q", when, p, !served, o.Lines())
			}
		}
	}
	check(t, o, one)
	check(t, o, two)
	both(true, "lists fine")

	broken = errors.New("the list config/sensitive-terms.txt is empty")
	both(false, "broken, before any check")
	if !o.Due(one.Project, clk.Now()) {
		t.Error("a broken list waits for the next recheck to be told")
	}
	// The daemon's loop: only what is due is checked.
	loop := func() {
		for _, tg := range []ObTarget{one, two} {
			if o.Due(tg.Project, clk.Now()) {
				check(t, o, tg)
			}
		}
	}
	loop()
	check(t, o, one)
	check(t, o, two)
	if len(told) != 1 || !strings.Contains(told[0], "config/sensitive-terms.txt") {
		t.Errorf("told %q", told)
	}
	if o.Due(one.Project, clk.Now()) {
		t.Error("checked again at once although told")
	}
	if lines := strings.Join(o.Lines(), "\n"); !strings.Contains(lines, "config/sensitive-terms.txt") {
		t.Errorf("status: %s", lines)
	}

	if len(owner) != 1 || !strings.Contains(owner[0], "config/sensitive-terms.txt") || !strings.Contains(owner[0], "自动恢复") {
		t.Errorf("owner told %q", owner)
	}
	restarted := &Onboarding{DB: o.DB, Clock: clk}
	check(t, restarted, one)
	if len(owner) != 1 || len(told) != 1 {
		t.Errorf("a restart told again: %q", owner)
	}

	broken = nil
	both(true, "repaired, no restart and no check")
	clk.Advance(time.Minute)
	loop()
	broken = errors.New("gone again: config/sensitive-terms.txt")
	clk.Advance(time.Minute)
	loop()
	if len(owner) != 2 || len(told) != 2 {
		t.Errorf("a second breakage the same day: owner %q, told %q", owner, told)
	}
}

package deploy

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:keeper-reports-config-error-once (D-348): the keeper loop tells the
// owner about a poll error once while its text stays the same, again when the
// text changes, and again when it comes back after having gone away.
func TestKeeperReportsConfigErrorOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	k, _ := newKeeper(r)
	var mu sync.Mutex
	var cur error
	var got []string
	k.Services = func() (map[string]*services.Service, error) {
		mu.Lock()
		defer mu.Unlock()
		return map[string]*services.Service{}, cur
	}
	k.Notify = func(s string) { mu.Lock(); got = append(got, s); mu.Unlock() }
	k.Tick = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	setErr := func(e error) { mu.Lock(); cur = e; mu.Unlock() }
	notices := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), got...) }
	setErr(errors.New("projects/pairfob.toml: l0: required"))
	go func() { _ = k.Run(ctx); close(done) }()
	step := func() { r.clk.BlockUntil(1); r.clk.Advance(k.Tick); r.clk.BlockUntil(1) } // returns once the next poll is done

	step() // second poll, same error
	step() // third poll, same error
	if n := notices(); len(n) != 1 || !strings.Contains(n[0], "projects/pairfob.toml: l0: required") {
		t.Fatalf("the same error three polls running must be reported once: %q", n)
	}
	setErr(nil)
	step() // healthy poll
	setErr(errors.New("projects/pairfob.toml: l0: required"))
	step() // the error is back
	if n := notices(); len(n) != 2 {
		t.Fatalf("an error that returns after going away is reported again: %q", n)
	}
	setErr(errors.New("projects/pairfob.toml: unknown key \"x\""))
	step()
	n := notices()
	if len(n) != 3 || !strings.Contains(n[2], "unknown key") {
		t.Fatalf("a different error is a new notice: %q", n)
	}
	cancel()
	r.clk.Advance(k.Tick) // sync-advance: cancel alone ends the loop
	<-done
}

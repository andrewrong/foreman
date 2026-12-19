package toolwire

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
)

// test:toolwire-one-tool-list (D-537): the watch and the table name the same tools.
func TestToolwireOneToolList(t *testing.T) {
	if !reflect.DeepEqual(toolmise.Tools(), toolver.Tools()) {
		t.Fatalf("toolmise %v and toolver %v list different tools", toolmise.Tools(), toolver.Tools())
	}
}

type steps struct {
	log     []string
	block   chan struct{} // a step named "slow" waits on it
	entered chan struct{}
}

func (s *steps) step(name string, err error) Step {
	return Step{Name: name, Run: func(ctx context.Context) error {
		s.log = append(s.log, name)
		if name == "slow" {
			close(s.entered)
			select {
			case <-s.block:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return err
	}}
}

// test:toolwire-runner-off-tick (D-537): Start returns at once while a step
// runs, a second Start while one runs does nothing, a failing step does not
// stop the next one and shows in Failures, and a cancelled ctx ends the run.
func TestToolwireRunnerOffTick(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	s := &steps{block: make(chan struct{}), entered: make(chan struct{})}
	r := NewRunner(clk, []Step{s.step("slow", nil), s.step("bad", errors.New("mise broke")), s.step("last", nil)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.Start(ctx) // returns although the first step blocks
	<-s.entered
	r.Start(ctx) // busy: no second run
	clk.Advance(time.Hour)
	r.Start(ctx)
	close(s.block)
	r.Wait()
	if want := []string{"slow", "bad", "last"}; !slices.Equal(s.log, want) {
		t.Fatalf("steps ran %v, want %v (one run, failing step does not stop the next)", s.log, want)
	}
	f := r.Failures()
	if len(f) != 1 || !strings.Contains(f[0], "bad") || !strings.Contains(f[0], "mise broke") {
		t.Fatalf("failures %q", f)
	}
}

// test:toolwire-runner-stops-on-cancel (D-537): daemon shutdown ends a step that
// is waiting and Wait returns; a cancelled run is not a failure to show.
func TestToolwireRunnerStopsOnCancel(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	s := &steps{block: make(chan struct{}), entered: make(chan struct{})}
	r := NewRunner(clk, []Step{s.step("slow", nil), s.step("after", nil)})
	ctx, cancel := context.WithCancel(context.Background())
	r.Start(ctx)
	<-s.entered
	cancel()
	r.Wait()
	if slices.Contains(s.log, "after") {
		t.Fatalf("a step started after shutdown: %v", s.log)
	}
	if f := r.Failures(); len(f) != 0 {
		t.Fatalf("shutdown shown as failure: %q", f)
	}
}

// test:toolwire-runner-every (D-537): runs are at least Every apart, and a step
// that failed shows no more once it succeeds.
func TestToolwireRunnerEvery(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	var fail = errors.New("x")
	var n int
	r := NewRunner(clk, []Step{{Name: "a", Run: func(context.Context) error {
		n++
		if n == 1 {
			return fail
		}
		return nil
	}}})
	ctx := context.Background()
	r.Start(ctx)
	r.Wait()
	r.Start(ctx)
	r.Wait()
	if n != 1 {
		t.Fatalf("ran %d times inside the period", n)
	}
	if len(r.Failures()) != 1 {
		t.Fatalf("failures %q", r.Failures())
	}
	clk.Advance(Every)
	r.Start(ctx)
	r.Wait()
	if n != 2 || len(r.Failures()) != 0 {
		t.Fatalf("n=%d failures=%q after the next period", n, r.Failures())
	}
}

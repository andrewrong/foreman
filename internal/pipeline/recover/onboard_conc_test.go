package recover

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const gitleaksWorkflow = "on: push\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"

// test:onboarding-checks-overlap (D-364): the checks of two projects run at
// the same time.
func TestOnboardingChecksOverlap(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	o := &Onboarding{DB: stores.Global, Clock: clk}
	dir := t.TempDir()
	var wg sync.WaitGroup
	entered := make(chan struct{}, 2)
	bothIn := make(chan struct{})
	target := func(name string) ObTarget {
		return ObTarget{Project: name, Tracking: true, GlobalTerms: filepath.Join(dir, "g.txt"), ProjectTerms: filepath.Join(dir, name+".terms.txt"),
			Workflows: func(context.Context) (map[string]string, error) {
				entered <- struct{}{}
				<-bothIn // returns only when the other project's check is inside as well
				return map[string]string{"s.yml": gitleaksWorkflow}, nil
			},
			Scan: func(context.Context, []string) (privguard.Baseline, error) { return privguard.Baseline{}, nil }}
	}
	for _, n := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := o.Check(ctx, target(n)); err != nil {
				t.Error(err)
			}
		}()
	}
	<-entered
	<-entered // red: with one check at a time the second never enters
	close(bothIn)
	wg.Wait()
	if !o.Served("a") || !o.Served("b") {
		t.Fatalf("served a=%v b=%v after both checks", o.Served("a"), o.Served("b"))
	}
}

// test:onboarding-rechecks-in-parallel (D-364): the pass checks the due
// projects at most `parallel` at a time, skips the ones not due, and a project
// whose check errors never holds another one back.
func TestOnboardingRechecksInParallel(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	o := &Onboarding{DB: stores.Global, Clock: clk}
	dir := t.TempDir()
	var cur, peak atomic.Int32
	entered := make(chan struct{}, 16)
	gate := make(chan struct{})
	target := func(name string, g chan struct{}) ObTarget {
		return ObTarget{Project: name, Tracking: true, GlobalTerms: filepath.Join(dir, "g.txt"), ProjectTerms: filepath.Join(dir, name+".terms.txt"),
			Workflows: func(context.Context) (map[string]string, error) {
				n := cur.Add(1)
				defer cur.Add(-1)
				for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
				}
				entered <- struct{}{}
				<-g
				if name == "bad" {
					return nil, errors.New("connection refused")
				}
				return map[string]string{"s.yml": gitleaksWorkflow}, nil
			},
			Scan: func(context.Context, []string) (privguard.Baseline, error) { return privguard.Baseline{}, nil }}
	}
	// "fresh" was checked a moment ago, so it is not due.
	open := make(chan struct{})
	close(open)
	if _, err := o.Check(ctx, target("fresh", open)); err != nil {
		t.Fatal(err)
	}
	<-entered
	names := []string{"a", "b", "bad", "d", "e", "f", "fresh"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		o.CheckDue(ctx, names, 4, func(n string) { _, _ = o.Check(ctx, target(n, gate)) })
	}()
	for i := 0; i < 4; i++ {
		<-entered // four checks are inside at once
	}
	close(gate)
	<-done

	if got := peak.Load(); got != 4 {
		t.Errorf("peak of simultaneous checks = %d, want 4", got)
	}
	for _, n := range names {
		if want := n != "bad"; o.Served(n) != want {
			t.Errorf("project %s: served = %v, want %v", n, o.Served(n), want)
		}
	}
	if len(entered) != 2 { // the other two due projects ran too; "fresh" did not
		t.Errorf("%d more checks started after the first four, want 2", len(entered))
	}
}

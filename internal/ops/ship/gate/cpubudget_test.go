package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/ops/cpubudget"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

// test:ship-gate-go-commands-use-cpu-budget (D-604): the gate's go commands wait
// for the CPU budget and run with the granted slots as GOMAXPROCS and go -p, so a
// full build or vet cannot run beside other heavy local tests.
func TestShipGateGoCommandsUseCpuBudget(t *testing.T) {
	r := newRepo(t)
	shim := t.TempDir()
	log := filepath.Join(shim, "log")
	script := "#!/bin/sh\necho \"$GOMAXPROCS $*\" >>" + log + "\n"
	if err := os.WriteFile(filepath.Join(shim, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOMAXPROCS", "1") // an inherited value must not beat the granted slots
	fk := clock.NewFake(time.Unix(1_800_000_000, 0))
	var zero atomic.Uint64
	b := &cpubudget.Budget{Dir: t.TempDir(), Clock: fk, Cores: func() int { return 10 },
		Load: func() float64 { return float64(zero.Load()) }}
	r.g.Config.CPU = b
	ctx := context.Background()

	held, err := b.Acquire(ctx, 6) // the whole budget of a 10-core machine
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.g.Fast(ctx, ship.GateInput{}) }()
	fk.BlockUntil(1) // go build ./... is queued for 4 slots
	if _, err := os.Stat(log); err == nil {
		t.Fatal("go build ran while the budget was exhausted")
	}
	held.Release()
	fk.Advance(cpubudget.Poll)
	if err := <-done; err != nil {
		t.Fatalf("Fast: %v\n%s", err, r.out)
	}
	raw, _ := os.ReadFile(log)
	got := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(got) != 2 || got[0] != "4 build -p 4 ./..." || got[1] != "4 vet -p 4 ./..." {
		t.Errorf("go commands = %q, want build and vet with 4 slots", got)
	}
}

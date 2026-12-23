package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func stallRig(t *testing.T) (h http.Handler, life *Life, clk *clock.Fake, dir string, logs *[]string) {
	t.Helper()
	clk = clock.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	life = NewLife(clk, nil)
	home := t.TempDir()
	var lines []string
	src := Source{Work: newWork(t), Clock: clk, Home: home, Lifecycle: life.Hooks(),
		Logf: func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }}
	return src.ServiceHandler(), life, clk, filepath.Join(home, "logs", "stall-dumps"), &lines
}

func dumpFiles(t *testing.T, dir string) []string {
	t.Helper()
	es, _ := os.ReadDir(dir)
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// test:stall-dump-before-restart (D-587): the first /health that reports a
// stalled loop writes every goroutine stack to a durable file and logs where;
// the same stall does not write again; a later stall does.
func TestStallDumpBeforeRestart(t *testing.T) {
	h, life, clk, dir, logs := stallRig(t)

	if code, _ := call(t, h, "GET", HealthPath, ""); code != http.StatusOK {
		t.Fatalf("fresh health: %d", code)
	}
	if n := dumpFiles(t, dir); len(n) != 0 {
		t.Fatalf("healthy daemon wrote a dump: %v", n)
	}

	clk.Advance(TickStale + time.Minute)
	if code, _ := call(t, h, "GET", HealthPath, ""); code != http.StatusServiceUnavailable {
		t.Fatalf("stalled health: %d", code)
	}
	names := dumpFiles(t, dir)
	if len(names) != 1 || names[0] != "goroutines-20261223T090400Z.txt" {
		t.Fatalf("dump files: %v", names)
	}
	raw, err := os.ReadFile(filepath.Join(dir, names[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"the scheduler loop has not ticked", "goroutine ", "TestStallDumpBeforeRestart"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("dump lacks %q", want)
		}
	}
	if len(*logs) != 1 || !strings.Contains((*logs)[0], filepath.Join(dir, names[0])) {
		t.Errorf("log lines do not say where the dump is: %v", *logs)
	}

	// The same stall, probed again, keeps the one dump.
	clk.Advance(30 * time.Second)
	call(t, h, "GET", HealthPath, "")
	if n := dumpFiles(t, dir); len(n) != 1 {
		t.Errorf("same stall wrote again: %v", n)
	}

	// The loop recovers, then stalls again: a new episode, a new dump.
	life.Ticked()
	call(t, h, "GET", HealthPath, "")
	clk.Advance(TickStale + time.Minute)
	call(t, h, "GET", HealthPath, "")
	if n := dumpFiles(t, dir); len(n) != 2 {
		t.Errorf("second stall: %v", n)
	}
}

// test:stall-dump-bounded (D-587): only the newest StallDumpKeep dumps stay,
// and one dump is cut at StallDumpMaxBytes.
func TestStallDumpBounded(t *testing.T) {
	h, life, clk, dir, _ := stallRig(t)
	for range StallDumpKeep + 3 {
		clk.Advance(TickStale + time.Minute)
		call(t, h, "GET", HealthPath, "")
		life.Ticked()
		call(t, h, "GET", HealthPath, "")
	}
	names := dumpFiles(t, dir)
	if len(names) != StallDumpKeep {
		t.Fatalf("kept %d dumps, want %d: %v", len(names), StallDumpKeep, names)
	}
	for _, n := range names { // the first stall's dump is the oldest and is gone
		if n == "goroutines-20261223T090400Z.txt" {
			t.Errorf("oldest dump survived: %v", names)
		}
	}
	if got := capDump([]byte(strings.Repeat("x", StallDumpMaxBytes+10))); len(got) > StallDumpMaxBytes+200 {
		t.Errorf("dump not capped: %d bytes", len(got))
	}
}

// test:stall-dump-not-for-other-503 (D-587): a daemon that is unhealthy for
// another reason (launch failures) has no stuck loop to dump.
func TestStallDumpNotForOther503(t *testing.T) {
	h, life, _, dir, _ := stallRig(t)
	life.Launched(os.ErrPermission)
	if code, _ := call(t, h, "GET", HealthPath, ""); code != http.StatusServiceUnavailable {
		t.Fatalf("launch failure health: %d", code)
	}
	if n := dumpFiles(t, dir); len(n) != 0 {
		t.Errorf("dump for a launch failure: %v", n)
	}
}

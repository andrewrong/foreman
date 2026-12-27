package model

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// test:cmd-times-slowest-bounded (D-541 3): the stored form keeps the slowest
// entries only, with start offsets from the earliest command, labels cut to a bound.
func TestCmdTimesSlowestBounded(t *testing.T) {
	var jsonl strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&jsonl, `{"p":"l0","l":"cmd%d %s","s":%d,"d":%d,"x":0}`+"\n", i, strings.Repeat("x", 500), 1_000_000+int64(i)*1000, int64(i)*10)
	}
	got := ParseCmdRecord(StoreCmdTimes(jsonl.String(), 10)).Cmds
	if len(got) != 10 {
		t.Fatalf("kept %d entries, want 10", len(got))
	}
	if got[0].DurMS != 290 || got[9].DurMS != 200 {
		t.Errorf("durations %d..%d, want 290 down to 200", got[0].DurMS, got[9].DurMS)
	}
	if got[0].StartMS != 29_000 {
		t.Errorf("offset %dms, want 29000 from the earliest start", got[0].StartMS)
	}
	if len([]rune(got[0].Label)) > MaxCmdLabel {
		t.Errorf("label has %d runes, want at most %d", len([]rune(got[0].Label)), MaxCmdLabel)
	}
	if ParseCmdTimes("") != nil || ParseCmdTimes("not json") != nil {
		t.Error("unparseable input must give no entries")
	}
}

// test:cmd-times-totals-not-cut (D-641): the category totals are taken over every command, not only the kept
// slowest ones; an old stored array still reads.
func TestCmdTimesTotalsNotCut(t *testing.T) {
	var jsonl strings.Builder
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&jsonl, `{"p":"l0","k":"test","l":"a","s":%d,"d":100,"c":250,"x":0}`+"\n", i)
		fmt.Fprintf(&jsonl, `{"p":"replay","k":"test","l":"b","s":%d,"d":10,"c":5,"x":0}`+"\n", i)
	}
	got := ParseCmdRecord(StoreCmdTimes(jsonl.String(), 10))
	want := []CmdTotal{{Phase: "l0", Kind: "test", Count: 12, WallMS: 1200, CPUMS: 3000}, {Phase: "replay", Kind: "test", Count: 12, WallMS: 120, CPUMS: 60}}
	if len(got.Cmds) != 10 || !slices.Equal(got.Totals, want) {
		t.Errorf("cmds %d totals %+v, want 10 and %+v", len(got.Cmds), got.Totals, want)
	}
	old := ParseCmdRecord(`[{"p":"l0","l":"go vet","s":0,"d":4,"x":0}]`)
	if len(old.Cmds) != 1 || old.Totals != nil || old.CPUMS != 0 {
		t.Errorf("old array %+v", old)
	}
	if (CmdRecord{}).JSON() != "" || ParseCmdRecord((CmdRecord{CPUMS: 7}).JSON()).CPUMS != 7 {
		t.Error("session record round trip")
	}
}

// test:cmd-kind (D-641)
func TestCmdKind(t *testing.T) {
	for cmd, want := range map[string]string{
		"go test ./...": "test", "bun test": "test", "npm run test": "test", "uv run pytest -q": "test",
		"sh -c cd web && npx vitest run": "test", "go vet ./... && go test ./x": "test",
		"go vet ./...": "lint", "golangci-lint run": "lint", "sh -c gofmt -l .": "lint", "bash tools/arch-check.sh": "lint",
		"npm ci": "install", "go mod download": "install", "pip install pytest": "install", "pnpm install": "install",
		"go build ./...": "other", "sh -c cat latest.txt": "other",
	} {
		if got := CmdKind(strings.Fields(cmd), false); got != want {
			t.Errorf("%q: %s, want %s", cmd, got, want)
		}
	}
	if got := CmdKind([]string{"make", "deps"}, true); got != "install" {
		t.Errorf("prepare step: %s", got)
	}
	for cmd, want := range map[string]bool{
		"go vet ./...": true, "go run ./scripts/arch && go-arch-lint check": true,
		"go build ./... && go vet ./...": false, "cd web && pnpm lint": false, "npm run test:lint": false,
	} {
		if got := LintOnly([]string{"sh", "-c", cmd}); got != want {
			t.Errorf("%q: lint only %v, want %v", cmd, got, want)
		}
	}
	if CPUMillis(0) != 0 || CPUMillis(time.Microsecond) != 1 || CPUMillis(1500*time.Millisecond) != 1500 {
		t.Error("CPU rounds up: a measured command never reads as unrecorded")
	}
}

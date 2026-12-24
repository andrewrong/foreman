package opscmd_test

import (
	"bytes"
	"context"
	"github.com/andrewrong/foreman/internal/cli/opscmd"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:runs-waste-command (D-166): `foreman runs waste` reads the databases
// read-only and prints the Chinese table; bad arguments and a missing
// database are refused.
func TestRunsWasteCommand(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	st, err := sqlite.Open(context.Background(), filepath.Join(home, "db"), clock.NewFake(now))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := opscmd.RunsWaste(context.Background(), home, now, 48*time.Hour, "48h", &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "最近 48h 的轮数分析：0 个 Run 有保留的事件流") {
		t.Errorf("output:\n%s", out.String())
	}

	out.Reset()
	errb.Reset()
	t.Setenv("FOREMAN_HOME", t.TempDir())
	if code := run([]string{"runs", "waste"}, &out, &errb); code != 1 {
		t.Errorf("without a database: code %d, want 1 (stderr %q)", code, errb.String())
	}
	for _, args := range [][]string{{"runs"}, {"runs", "other"}, {"runs", "waste", "--since", "soon"}, {"runs", "waste", "extra"}} {
		errb.Reset()
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	for in, want := range map[string]time.Duration{"24h": 24 * time.Hour, "3d": 72 * time.Hour, "90m": 90 * time.Minute} {
		if got, err := opscmd.ParseWindow(in); err != nil || got != want {
			t.Errorf("opscmd.ParseWindow(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}

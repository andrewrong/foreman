package supervise

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// test:check-status-text-lists-active-problems (D-480): the status text of a
// service lists each active checker problem, in key order, led by the "；"
// that joins it to the status line; none, or only the bookkeeping of checkers
// that found nothing, is empty.
func TestCheckStatusTextListsActiveProblems(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got := CheckText(dir); got != "" {
		t.Fatalf("no record: %q", got)
	}
	WriteChecks(dir, CheckState{HealthBad: 2})
	if got := CheckText(dir); got != "" {
		t.Fatalf("bookkeeping only: %q", got)
	}
	WriteChecks(dir, CheckState{Problems: map[string]CheckProblem{
		"quiet":       {Since: time.Date(2026, 3, 4, 5, 6, 0, 0, time.Local), Detail: "已超过 1h0m0s 没有新的日志输出"},
		"error_spike": {Since: time.Date(2026, 3, 4, 7, 8, 0, 0, time.Local), Detail: "最近 10 分钟匹配 25 行错误日志"},
	}})
	want := "；检查问题：最近 10 分钟匹配 25 行错误日志（自 03-04 07:08）；检查问题：已超过 1h0m0s 没有新的日志输出（自 03-04 05:06）"
	if got := CheckText(dir); got != want {
		t.Fatalf("text %q, want %q", got, want)
	}
	// A data directory the walk gave up on is shown, but is not a problem.
	WriteChecks(dir, CheckState{Disk: DiskScan{TooLarge: true}})
	if got, want := CheckText(dir), "；数据目录条目过多，无法测量磁盘增长"; got != want {
		t.Fatalf("too large: %q, want %q", got, want)
	}
}

// test:check-state-round-trips (D-480): the record under run/ keeps every
// counter a checker needs after a keeper restart, a damaged record reads as
// none, and the file is private.
func TestCheckStateRoundTrips(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	in := CheckState{
		Problems:  map[string]CheckProblem{"health_fail": {Since: at, Detail: "d"}},
		HealthBad: 3,
		Log:       LogScan{Started: true, Ino: 7, Offset: 99, Since: at, WindowStart: at, Count: 4, History: []int{1, 2}, LastOutput: at},
		Disk:      DiskScan{Tried: at, TooLarge: true, Samples: []DiskSample{{At: at, Bytes: 5}}},
	}
	WriteChecks(dir, in)
	got := ReadChecks(dir)
	if !got.Log.Since.Equal(at) || got.Log.Offset != 99 || got.Log.Ino != 7 || got.Log.Count != 4 || len(got.Log.History) != 2 || got.HealthBad != 3 ||
		got.Problems["health_fail"].Detail != "d" || !got.Disk.TooLarge || got.Disk.Samples[0].Bytes != 5 || !got.Disk.Tried.Equal(at) || !got.Log.LastOutput.Equal(at) || !got.Log.WindowStart.Equal(at) || !got.Log.Started {
		t.Fatalf("round trip: %+v", got)
	}
	p := filepath.Join(dir, "run", CheckFileName)
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("record: %v %v", fi, err)
	}
	if err := os.WriteFile(p, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadChecks(dir); got.HealthBad != 0 || len(got.Problems) != 0 {
		t.Fatalf("a damaged record must read as none: %+v", got)
	}
}

package supervise

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CheckFileName is the record of the checkers (D-480) under <service dir>/run;
// `foreman status` reads it in another process than the keeper.
const CheckFileName = "checks.json"

// CheckState is what the checkers of one service remember between passes and
// keeper restarts: the problems that are open (one owner notice each, one when
// they clear), the count of failed health checks, the read position and
// windows of the log, and the data directory samples.
type CheckState struct {
	Problems  map[string]CheckProblem `json:"problems,omitempty"`
	HealthBad int                     `json:"health_bad,omitempty"`
	Log       LogScan                 `json:"log"`
	Disk      DiskScan                `json:"disk"`
}

// CheckProblem is one open episode: when it began and the status wording.
type CheckProblem struct {
	Since  time.Time `json:"since"`
	Detail string    `json:"detail"`
}

// LogScan is the log reading. Host services: Ino and Offset are where the
// last pass stopped in the log file. Docker services: Since is the time of the
// last good `docker compose logs` ask. WindowStart, Count and History are the
// 10 minute windows of matching lines; LastOutput is when the log last grew.
type LogScan struct {
	Started     bool      `json:"started,omitempty"`
	Ino         uint64    `json:"ino,omitempty"`
	Offset      int64     `json:"offset,omitempty"`
	Since       time.Time `json:"since,omitzero"`
	WindowStart time.Time `json:"window_start,omitzero"`
	Count       int       `json:"count,omitempty"`
	History     []int     `json:"history,omitempty"`
	LastOutput  time.Time `json:"last_output,omitzero"`
}

// DiskScan is the data directory measuring: when it was last tried, whether
// the walk gave up because the directory is too large to measure (status shows
// it, the owner is not told), and the samples of the last day.
type DiskScan struct {
	Tried    time.Time    `json:"tried,omitzero"`
	TooLarge bool         `json:"too_large,omitempty"`
	Samples  []DiskSample `json:"samples,omitempty"`
}

// DiskSample is the size of the data directory at one time.
type DiskSample struct {
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

func checkPath(dir string) string { return filepath.Join(dir, "run", CheckFileName) }

// ReadChecks returns the record in dir; a missing or damaged one reads as none.
func ReadChecks(dir string) CheckState {
	var st CheckState
	raw, err := os.ReadFile(checkPath(dir))
	if err != nil || json.Unmarshal(raw, &st) != nil {
		return CheckState{}
	}
	return st
}

// WriteChecks replaces the record in dir.
func WriteChecks(dir string, st CheckState) {
	_ = os.MkdirAll(filepath.Dir(checkPath(dir)), 0o700)
	raw, _ := json.Marshal(st)
	tmp := checkPath(dir) + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, checkPath(dir))
	}
}

// CheckText is the status suffix of the open checker problems of the service
// in dir, in key order, then the note that its data directory is too large to
// measure; empty when there is neither.
func CheckText(dir string) string {
	st := ReadChecks(dir)
	keys := make([]string, 0, len(st.Problems))
	for k := range st.Problems {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		p := st.Problems[k]
		fmt.Fprintf(&b, "；检查问题：%s（自 %s）", p.Detail, p.Since.Local().Format("01-02 15:04"))
	}
	if st.Disk.TooLarge {
		b.WriteString("；数据目录条目过多，无法测量磁盘增长")
	}
	return b.String()
}

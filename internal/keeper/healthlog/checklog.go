package healthlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Per-check log (D-501): every health check of a service, passes included, one
// line each in run/health-checks.jsonl, for the history bar of foreman web.
// Unlike the transition log it is append-only on the hot path: a check is one
// O_APPEND write, no fsync and no rewrite. The file is rewritten (atomically)
// only when its oldest line is an hour past the window (about once an hour at
// one check a minute) or it grew past checkMaxBytes (a flood of long lines).
const (
	CheckFileName = "health-checks.jsonl"
	CheckWindow   = 24 * time.Hour
	CheckMax      = 1500

	trimLag       = time.Hour
	checkMaxBytes = 1 << 20
)

// Check is one health check: when, whether it passed, and what it saw (the HTTP
// status, or the error text when nothing answered).
type Check struct {
	At   time.Time `json:"at"`
	OK   bool      `json:"ok"`
	Code int       `json:"code,omitempty"`
	Err  string    `json:"err,omitempty"`
}

func checkPath(dir string) string { return filepath.Join(dir, "run", CheckFileName) }

// ReadChecks returns the recorded checks, oldest first; unreadable lines are
// skipped.
func ReadChecks(dir string) []Check {
	raw, err := os.ReadFile(checkPath(dir))
	if err != nil {
		return nil
	}
	return parseChecks(raw)
}

func parseChecks(raw []byte) []Check {
	var out []Check
	for _, l := range bytes.Split(raw, []byte("\n")) {
		var c Check
		if json.Unmarshal(l, &c) == nil && !c.At.IsZero() {
			out = append(out, c)
		}
	}
	return out
}

// RecordCheck appends c. Best effort: a write that fails loses the check, never
// the keeper's pass. The keeper loop is the only writer of a service's file.
func RecordCheck(dir string, c Check) {
	c.At = c.At.UTC()
	if r := []rune(c.Err); len(r) > DetailMax {
		c.Err = string(r[:DetailMax]) + "…"
	}
	line, err := json.Marshal(c)
	if err != nil || os.MkdirAll(filepath.Join(dir, "run"), 0o700) != nil {
		return
	}
	p := checkPath(dir)
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, werr := f.Write(append(line, '\n'))
	_ = f.Close()
	if werr == nil && needsTrim(p, c.At) {
		trimChecks(p, c.At)
	}
}

// needsTrim reads the first line only: the file is in time order.
func needsTrim(p string, now time.Time) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var first Check
	l, _ := bufio.NewReader(f).ReadBytes('\n')
	if json.Unmarshal(l, &first) == nil && now.Sub(first.At) > CheckWindow+trimLag {
		return true
	}
	fi, err := f.Stat()
	return err == nil && fi.Size() > checkMaxBytes
}

func trimChecks(p string, now time.Time) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	cs := parseChecks(raw)
	cut := 0
	for cut < len(cs)-1 && !cs[cut].At.After(now.Add(-CheckWindow)) {
		cut++
	}
	cs = cs[cut:]
	if len(cs) > CheckMax {
		cs = cs[len(cs)-CheckMax:]
	}
	var buf bytes.Buffer
	for _, c := range cs {
		b, _ := json.Marshal(c)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, buf.Bytes(), 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

package healthlog_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
)

func checkFile(dir string) string { return filepath.Join(dir, "run", healthlog.CheckFileName) }

// test:health-check-log-appends-every-check (D-501): every check is one line,
// passes included; a later check only appends (the earlier bytes are not
// rewritten); a long error is cut; the reader skips damaged lines.
func TestHealthCheckLogAppendsEveryCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	healthlog.RecordCheck(dir, healthlog.Check{At: at(0), OK: true, Code: 200})
	first, err := os.ReadFile(checkFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	wantFirst := `{"at":"2026-12-10T00:00:00Z","ok":true,"code":200}` + "\n"
	if string(first) != wantFirst {
		t.Fatalf("line %q, want %q", first, wantFirst)
	}
	healthlog.RecordCheck(dir, healthlog.Check{At: at(0).Add(time.Minute), Code: 503})
	healthlog.RecordCheck(dir, healthlog.Check{At: at(0).Add(2 * time.Minute), Err: strings.Repeat("x", 1000)})
	raw, _ := os.ReadFile(checkFile(dir))
	if !strings.HasPrefix(string(raw), wantFirst) {
		t.Fatalf("an earlier line was rewritten: %q", raw)
	}
	f, _ := os.OpenFile(checkFile(dir), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("not json\n")
	_ = f.Close()
	got := healthlog.ReadChecks(dir)
	if len(got) != 3 || got[0].Code != 200 || !got[0].OK || got[1].OK || got[1].Code != 503 {
		t.Fatalf("checks = %+v", got)
	}
	if n := len([]rune(got[2].Err)); n > healthlog.DetailMax+1 || n < 10 {
		t.Fatalf("error length %d, want it cut to %d", n, healthlog.DetailMax)
	}
}

// test:health-check-log-is-bounded (D-501): a check written long after the
// oldest drops what fell out of the 24 hour window and keeps the rest; a flood
// of long lines is cut back to the newest CheckMax.
func TestHealthCheckLogIsBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range 5 {
		healthlog.RecordCheck(dir, healthlog.Check{At: at(0).Add(time.Duration(i) * time.Minute), OK: true, Code: 200})
	}
	late := at(0).Add(healthlog.CheckWindow + 2*time.Hour)
	healthlog.RecordCheck(dir, healthlog.Check{At: late, OK: true, Code: 200})
	got := healthlog.ReadChecks(dir)
	if len(got) != 1 || !got[0].At.Equal(late) {
		t.Fatalf("after the window: %+v, want only the new check", got)
	}
	d2 := t.TempDir()
	long := strings.Repeat("e", healthlog.DetailMax)
	n := 6000
	for i := range n {
		healthlog.RecordCheck(d2, healthlog.Check{At: late.Add(time.Duration(i) * time.Second), Err: long})
	}
	got = healthlog.ReadChecks(d2)
	if len(got) < healthlog.CheckMax || len(got) > n-1000 {
		t.Fatalf("checks = %d, want the file cut back to about %d", len(got), healthlog.CheckMax)
	}
	if !got[len(got)-1].At.Equal(late.Add(time.Duration(n-1) * time.Second)) {
		t.Fatalf("the newest check was lost: %+v", got[len(got)-1])
	}
}

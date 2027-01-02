package failure

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/suite"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

func timedOutVerdict() stagecheck.Health {
	return stagecheck.Health{Env: true, TimedOut: 10 * time.Minute, Command: []string{"go", "test", "./..."},
		Detail:  `L0 command "go" timed out after 10m0s (l0_budget.timeout)`,
		LogTail: "go: writing stat cache: open /m/v1.info: operation not permitted\nok  p/a"}
}

// test:health-env-retry-bounded (D-694): an environment or timeout failure on
// an unchanged head is checked again with backoff, at most four times a day,
// and one passing retry reopens the project.
func TestHealthEnvRetryBounded(t *testing.T) {
	r := newPreflightRig(t)
	r.verdict = timedOutVerdict()
	if !r.tick() {
		t.Fatal("first check did not run")
	}
	for i, wait := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute} {
		r.clk.Advance(wait - time.Second)
		if r.tick() {
			t.Fatalf("retry %d ran before %s", i+1, wait)
		}
		r.clk.Advance(time.Second)
		if !r.tick() {
			t.Fatalf("retry %d did not run after %s", i+1, wait)
		}
	}
	r.h = r.build() // a restart does not refill the day's budget
	r.tick()        // the forced check after a start (D-411)
	runs := r.runs
	r.clk.Advance(2 * time.Hour)
	if r.tick() || r.runs != runs || r.h.Open() {
		t.Fatalf("retried past the daily maximum: %d runs, open %v", r.runs, r.h.Open())
	}
	r.clk.Advance(24 * time.Hour)
	r.verdict = stagecheck.Health{OK: true}
	if !r.tick() || !r.h.Open() {
		t.Fatal("the next day's retry did not reopen the project")
	}
}

// A failure of the project's own tests is not retried on the same head.
func TestHealthOwnTestFailureNotRetried(t *testing.T) {
	r := newPreflightRig(t)
	r.verdict = stagecheck.Health{Command: []string{"go", "test", "./..."}, LogTail: "--- FAIL: TestSum"}
	r.tick()
	r.clk.Advance(time.Hour)
	if r.tick() {
		t.Error("a test failure was checked again on the same head")
	}
}

// test:health-cause-structured (D-694): status, the main-window note, the owner
// notice and the issue log name the command and the structured cause, never a
// line guessed out of the log; a timeout or kill does not feed the breaker.
func TestHealthCauseStructured(t *testing.T) {
	killed := timedOutVerdict()
	killed.TimedOut, killed.Killed, killed.Detail = 0, true, `L0 command "go" was killed`
	for _, c := range []struct {
		verdict stagecheck.Health
		want    string
	}{{timedOutVerdict(), "超过时限 10m0s 被终止"}, {killed, "进程被信号杀掉"}} {
		r := newPreflightRig(t)
		r.verdict = c.verdict
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
			t.Fatal(err)
		}
		r.h.Issues = NewIssueLog(home, r.clk)
		fed := 0
		r.h.OnEnv = func() { fed++ }
		r.tick()
		if fed != 0 || r.h.Open() {
			t.Errorf("breaker fed %d times, open %v", fed, r.h.Open())
		}
		status := r.h.PreflightLines()[0]
		got := []string{status}
		got = append(got, r.rows(`SELECT text FROM main_notes`)...)
		got = append(got, r.rows(`SELECT message FROM notify_queue`)...)
		if len(got) != 3 {
			t.Fatalf("status, note and notice: %q", got)
		}
		for _, text := range got {
			first := strings.SplitN(text, "日志末尾", 2)[0]
			if !strings.Contains(first, "go test ./...") || !strings.Contains(first, c.want) || strings.Contains(first, "operation not permitted") {
				t.Errorf("cause in %q, want %q", first, c.want)
			}
		}
		es := r.h.Issues.Entries()
		if len(es) != 1 || es[0].Reason != c.verdict.Detail {
			t.Errorf("issue log %+v, want reason %q", es, c.verdict.Detail)
		}
	}
}

// D-732: a reduced result is no pass of the whole suite: the next scheduled
// health check reads CI's verdict again although the head did not move. Status
// names the suite that ran here for want of a proof.
func TestHealthReducedCheckedAgain(t *testing.T) {
	r := newPreflightRig(t)
	const why = "仓库根 的整套测试无 CI 证明"
	r.verdict = stagecheck.Health{OK: true, Reduced: true, Left: suite.Left{Unproven: []string{why}}}
	if !r.tick() {
		t.Fatal("first check did not run")
	}
	if got := strings.Join(r.h.Lines(), "\n"); !strings.Contains(got, "："+why+"；合并检查和体检仍在本机跑整套测试") {
		t.Errorf("status does not say why: %q", got)
	}
	r.clk.Advance(HealthEvery - time.Second)
	if r.tick() {
		t.Fatal("checked again before the schedule")
	}
	r.clk.Advance(time.Second)
	r.verdict = stagecheck.Health{OK: true}
	if !r.tick() {
		t.Fatal("the reduced result was not checked again")
	}
	r.clk.Advance(HealthEvery)
	if r.tick() {
		t.Error("a full pass was checked again on the same head")
	}
}

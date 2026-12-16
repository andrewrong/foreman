package checks_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

func spikeNote(n int, avg string) string {
	return fmt.Sprintf("服务 ext 日志中的错误激增：最近 10 分钟匹配 %d 行，过去 24 小时每 10 分钟平均 %s 行", n, avg)
}

func calmNote(n int) string {
	return fmt.Sprintf("服务 ext 日志中的错误已恢复正常：最近 10 分钟匹配 %d 行", n)
}

// test:check-error-spike-needs-count-and-ratio (D-480): a 10 minute window
// alerts only with at least 20 matching lines AND at least 3 times the average
// window of the day before; the alert is one notice per episode, ends with one
// notice when a window is quiet (< 20 lines) again, and a later episode alerts
// again.
func TestCheckErrorSpikeNeedsCountAndRatio(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.tick() // first look: the window starts here
	for range 6 {
		r.window("ext", 6)
	}
	r.expect()
	r.window("ext", 20) // 20 lines and 3.3 times the average of 6
	r.expect(spikeNote(20, "6.0"))
	if got, want := supervise.CheckText(r.svc("ext").Dir), "；检查问题：最近 10 分钟匹配 20 行错误日志"+r.sinceText(); got != want {
		t.Fatalf("status text %q, want %q", got, want)
	}
	r.window("ext", 40)
	r.expect() // still the same episode
	r.window("ext", 2)
	r.expect(calmNote(2))
	r.window("ext", 2)
	r.expect()
	r.window("ext", 50) // history 6 x6, 20 40 2 2: average 10.0
	r.expect(spikeNote(50, "10.0"))

	t.Run("20 lines but under 3 times the average", func(t *testing.T) {
		r := newRig(t, ext)
		r.tick()
		for range 6 {
			r.window("ext", 10)
		}
		r.window("ext", 25)
		r.expect()
	})
	t.Run("3 times the average but under 20 lines", func(t *testing.T) {
		r := newRig(t, ext)
		r.tick()
		for range 6 {
			r.window("ext", 1)
		}
		r.window("ext", 19)
		r.expect()
	})
	t.Run("an hour of history is needed", func(t *testing.T) {
		r := newRig(t, ext)
		r.tick()
		r.ticks(50) // 5 quiet windows
		r.window("ext", 20)
		r.expect() // the 6th window has only 5 before it
		r.window("ext", 20)
		r.expect(spikeNote(20, "3.3")) // 20 lines against 20 in 6 windows
	})
}

// test:check-error-spike-reads-only-appended-bytes (D-480): the log is read
// from where the last pass stopped: what was there at the first look is never
// counted, a truncated or rotated file is read from its start, and half a line
// waits for its newline and is counted once.
func TestCheckErrorSpikeReadsOnlyAppendedBytes(t *testing.T) {
	t.Parallel()
	old := errLines(500)
	t.Run("old bytes are never counted", func(t *testing.T) {
		r := newRig(t, ext)
		r.appendLog("ext", old)
		r.tick()
		r.ticks(60)
		r.expect() // 500 old lines would be a spike in every window if they were read again
		r.window("ext", 25)
		r.expect(spikeNote(25, "0.0"))
	})
	t.Run("truncated", func(t *testing.T) {
		r := newRig(t, ext)
		r.appendLog("ext", old)
		r.tick()
		r.warm()
		if err := os.WriteFile(r.logPath("ext"), []byte(errLines(30)), 0o600); err != nil {
			t.Fatal(err)
		}
		r.ticks(10)
		r.expect(spikeNote(30, "0.0"))
	})
	t.Run("rotated", func(t *testing.T) {
		r := newRig(t, ext)
		r.appendLog("ext", errLines(10))
		r.tick()
		r.warm()
		if err := os.Rename(r.logPath("ext"), r.logPath("ext")+".1"); err != nil {
			t.Fatal(err)
		}
		r.appendLog("ext", errLines(60)) // larger than the old offset: only another file explains it
		r.ticks(10)
		r.expect(spikeNote(60, "0.0"))
	})
	t.Run("half a line", func(t *testing.T) {
		r := newRig(t, ext)
		r.tick()
		r.warm()
		r.appendLog("ext", errLines(20)+"ERROR half")
		r.ticks(10)
		r.expect(spikeNote(20, "0.0")) // the half line is not a line yet
		r.appendLog("ext", " a line\n")
		r.ticks(10)
		r.expect(calmNote(1))
	})
}

// test:check-error-spike-read-cap (D-480): a pass reads at most the last
// MaxRead bytes of what was appended, from a log file and from `docker
// compose logs` alike, and drops the line the cut fell in.
func TestCheckErrorSpikeReadCap(t *testing.T) {
	t.Parallel()
	// 500 lines of 20 bytes: the last 1024 bytes start 16 bytes into a line,
	// which is dropped, and 1020 bytes = 51 lines are left.
	var b strings.Builder
	for i := range 500 {
		fmt.Fprintf(&b, "ERROR %013d\n", i)
	}
	t.Run("file", func(t *testing.T) {
		r := newRig(t, ext)
		r.maxRead = 1024
		r.restart()
		r.tick()
		r.warm()
		r.appendLog("ext", b.String())
		r.ticks(10)
		r.expect(spikeNote(51, "0.0"))
	})
	t.Run("docker", func(t *testing.T) {
		r := newRig(t, "[services.ext]\nway = \"docker\"\nrepo = \"acme/ext\"\n")
		r.maxRead = 1024
		r.restart()
		supervise.WriteDocker(r.svc("ext").Dir, supervise.DockerState{State: supervise.DockerRunning})
		r.tick()
		r.warm()
		r.docker.out = b.String()
		r.ticks(10)
		r.expect(spikeNote(51, "0.0"))
	})
}

// test:check-error-spike-docker-uses-logs-since (D-480): a docker service's
// new output is what `docker compose logs --since` returns for the time of
// the last good ask; a failed ask is not counted and not forgotten, and a
// service whose containers do not run is not asked.
func TestCheckErrorSpikeDockerUsesLogsSince(t *testing.T) {
	t.Parallel()
	const web = "[services.ext]\nway = \"docker\"\nrepo = \"acme/ext\"\n"
	r := newRig(t, web)
	supervise.WriteDocker(r.svc("ext").Dir, supervise.DockerState{State: supervise.DockerRunning})
	r.tick()
	t1 := r.clk.Now()
	r.docker.err = fmt.Errorf("docker is down")
	r.tick()
	r.docker.err = nil
	r.docker.out = "web-1  | " + errLines(25)
	r.tick()
	t3 := r.clk.Now()
	r.tick()
	want := []time.Time{t1, t1, t3}
	if len(r.docker.sinces) != len(want) || !r.docker.sinces[0].Equal(want[0]) || !r.docker.sinces[1].Equal(want[1]) || !r.docker.sinces[2].Equal(want[2]) {
		t.Fatalf("since of each ask: %v, want %v", r.docker.sinces, want)
	}
	r.ticks(7)
	r.expect() // the window with the 25 lines had no history
	r.ticks(50)
	r.docker.out = errLines(25)
	r.ticks(10)
	r.expect(spikeNote(25, "4.2")) // history: 25 and five quiet windows

	r = newRig(t, web)
	supervise.WriteDocker(r.svc("ext").Dir, supervise.DockerState{State: supervise.DockerStopped})
	r.docker.out = errLines(60)
	r.ticks(12)
	r.expect()
	if len(r.docker.sinces) != 0 {
		t.Fatalf("a stopped service was asked for logs: %v", r.docker.sinces)
	}
}

// test:check-error-spike-custom-pattern (D-480): the service's own pattern
// replaces the default one.
func TestCheckErrorSpikeCustomPattern(t *testing.T) {
	t.Parallel()
	r := newRig(t, extWith(`error_pattern = "(?i)oops"`))
	r.tick()
	r.warm()
	r.appendLog("ext", strings.Repeat("ERROR a real one\n", 30)+strings.Repeat("an OOPS\n", 21))
	r.ticks(10)
	r.expect(spikeNote(21, "0.0"))
}

// test:check-error-spike-level-decides (D-486): with the default pattern a
// line that carries a level (logfmt level=, JSON "level", or a leading level
// word) counts only for error, fatal or panic whatever its message says; a line
// with no level counts on the word, but key=value counters such as error=0 do
// not. The INFO summary line is the one that raised a false alarm.
func TestCheckErrorSpikeLevelDecides(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.tick()
	r.warm()
	quiet := []string{
		`time=2026-12-16T10:00:00Z level=INFO msg="option_open_resolve_gap day=2026-12-16 cap=0 used=1 timeout=0 disconnect=0 error=0 run_err=none"`,
		`level=info msg="an error was handled"`,
		`level=WARN msg="fatal-looking panic text"`,
		`{"level":"info","msg":"error: retried fine"}`,
		`2026-12-16 10:00:00 INFO error recovered`,
		`[WARN] panic avoided`,
		`resolve done errors=3 error=0 err=nil run_err=none`,
	}
	r.appendLog("ext", strings.Repeat(strings.Join(quiet, "\n")+"\n", 5))
	r.ticks(10)
	r.expect() // 35 lines, none an error
	loud := []string{
		`time=2026-12-16T10:00:00Z level=ERROR msg="boom"`,
		`level=error msg=x`,
		`{"level":"ERROR","msg":"boom"}`,
		`{"ts":1,"level":"fatal","msg":"boom"}`,
		`level=panic msg=x`,
		`2026-12-16 10:00:00 ERROR boom`,
		`[ERROR] boom`,
		`ERROR: boom`,
		`panic: runtime error: index out of range`,
		`fatal error: all goroutines are asleep`,
		`request failed: error connecting`,
	}
	r.appendLog("ext", strings.Join(loud, "\n")+"\n"+strings.Join(loud[:10], "\n")+"\n")
	r.ticks(10)
	r.expect(spikeNote(21, "0.0"))
}

// test:check-quiet-needs-quiet-after (D-480): a service that prints nothing
// for longer than its quiet_after gets one notice, one more when it prints
// again; a service that declares no quiet_after, one that is off, and one
// that is not running are never reported quiet.
func TestCheckQuietNeedsQuietAfter(t *testing.T) {
	t.Parallel()
	r := newRig(t, `
[services.q]
way = "external"
run = ["/bin/q"]
[services.q.check]
quiet_after = "1h"

[services.plain]
way = "external"
run = ["/bin/plain"]

[services.off]
way = "external"
run = ["/bin/off"]
[services.off.check]
quiet_after = "1h"
off = ["quiet"]

[services.stopped]
way = "external"
run = ["/bin/stopped"]
[services.stopped.check]
quiet_after = "1h"
`)
	for _, n := range []string{"q", "plain", "off"} {
		r.live(n)
	}
	r.tick()
	r.ticks(60)
	r.expect() // exactly an hour is not longer than an hour
	r.tick()
	r.expect("服务 q 已超过 1h0m0s 没有新的日志输出")
	r.ticks(180)
	r.expect()
	since := r.clk.Now().Add(-180 * time.Minute).Local().Format("01-02 15:04")
	if got, want := supervise.CheckText(r.svc("q").Dir), "；检查问题：已超过 1h0m0s 没有新的日志输出（自 "+since+"）"; got != want {
		t.Fatalf("status text %q, want %q", got, want)
	}
	r.appendLog("q", "hello\n")
	r.tick()
	r.expect("服务 q 又有日志输出了")
}

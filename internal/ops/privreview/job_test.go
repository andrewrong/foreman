package privreview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// repos registers one repository of each kind privguard knows.
const repos = `version = 1
[[repo]]
name = "alpha"
path = "/src/alpha"
visibility = "public"
[[repo]]
name = "secret"
path = "/src/secret"
visibility = "private"
review = true
[[repo]]
name = "muted"
path = "/src/muted"
visibility = "public"
review = false
[[repo]]
name = "beta"
path = "/src/beta"
visibility = "public"
`

type rig struct {
	t     *testing.T
	dir   string // the fake privguard's answers and call log
	cfg   schema.PrivacyReview
	db    *sqlite.DB
	clk   *clock.Fake
	daily *Daily
	notes []string
	logs  []string
	limit int   // of a note; newRig sets the daemon's
	drop  error // what writing a note answers
}

// newRig has a fake privguard: for the repository /src/<name> it prints
// <dir>/<name>.out and exits with <dir>/<name>.code (clean when absent), and
// appends what it was called with to <dir>/calls.
func newRig(t *testing.T, at time.Time) *rig {
	t.Helper()
	r := &rig{t: t, dir: t.TempDir(), clk: clock.NewFake(at), daily: &Daily{}, limit: 2000}
	s, err := sqlite.Open(context.Background(), t.TempDir(), r.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	r.db = s.Global
	r.cfg = schema.PrivacyReview{Program: filepath.Join(r.dir, "privguard"), Home: t.TempDir(), At: "09:30"}
	testkit.WriteFileMode(t, r.cfg.Program, `#!/bin/sh
d=$(dirname "$0")
for last; do :; done
n=$(basename "$last")
echo "$*|$FOREMAN_HOME|${PATH%%:*}" >> "$d/calls"
if [ -n "$FOREMAN_PRIVACY_COSTS" ]; then echo '{"cost_usd":0.25}' >> "$FOREMAN_PRIVACY_COSTS"; fi
if [ -f "$d/$n.out" ]; then cat "$d/$n.out"; fi
if [ -f "$d/$n.code" ]; then exit $(cat "$d/$n.code"); fi
exit 0
`, 0o700)
	testkit.WriteFile(t, filepath.Join(r.cfg.Home, "config.toml"), repos)
	r.baseline("alpha")
	r.baseline("beta")
	return r
}

func (r *rig) baseline(name string) {
	testkit.WriteFile(r.t, filepath.Join(r.cfg.Home, "review", name+".json"), `{"version":1,"position":{"done":"abc"}}`)
}

func (r *rig) answer(name, code, out string) {
	testkit.WriteFile(r.t, filepath.Join(r.dir, name+".code"), code)
	testkit.WriteFile(r.t, filepath.Join(r.dir, name+".out"), out)
}

func (r *rig) tick() {
	var wg sync.WaitGroup
	r.daily.Tick(context.Background(), r.cfg, "/foreman-home", r.db, r.clk, &wg, Owner{Limit: r.limit,
		Note: func(_ context.Context, s string) error {
			r.notes = append(r.notes, s)
			return r.drop
		},
		Log: func(l string) { r.logs = append(r.logs, l) }})
	wg.Wait()
}

func (r *rig) calls() []string {
	b, _ := os.ReadFile(filepath.Join(r.dir, "calls"))
	return strings.FieldsFunc(string(b), func(c rune) bool { return c == '\n' })
}

func (r *rig) status() string { return strings.Join(r.daily.Lines(r.db), "\n") }

func want(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("%q does not contain %q", got, p)
		}
	}
}

func morning(h, m int) time.Time { return time.Date(2026, 12, 28, h, m, 0, 0, time.UTC) }

func TestPrivacyReviewOffWithoutProgram(t *testing.T) {
	r := newRig(t, morning(12, 0))
	r.cfg.Program = ""
	r.tick()
	if len(r.calls()) != 0 || r.status() != "" || len(r.notes) != 0 {
		t.Errorf("calls=%v status=%q notes=%v", r.calls(), r.status(), r.notes)
	}
}

func TestPrivacyReviewRunsOnceADay(t *testing.T) {
	r := newRig(t, morning(9, 0))
	r.tick()
	want(t, r.status(), "尚未运行")
	if n := len(r.calls()); n != 0 {
		t.Fatalf("ran before the configured time: %d calls", n)
	}
	r.clk.Advance(time.Hour)
	r.tick()
	calls := r.calls()
	if len(calls) != 2 {
		t.Fatalf("calls = %v, want alpha and beta only", calls)
	}
	self, _ := os.Executable()
	want(t, calls[0], "review --home "+r.cfg.Home+" /src/alpha|/foreman-home|"+filepath.Dir(self))
	want(t, calls[1], "/src/beta")
	want(t, r.status(), "2026-12-28 10:00", "alpha、beta", "发现 0 处", "$0.50")
	r.daily = &Daily{} // a restarted daemon
	r.clk.Advance(5 * time.Hour)
	r.tick()
	if n := len(r.calls()); n != 2 || len(r.notes) != 0 {
		t.Errorf("after a restart: %d calls, notes %v", n, r.notes)
	}
	r.clk.Advance(24 * time.Hour)
	r.tick()
	if n := len(r.calls()); n != 4 {
		t.Errorf("next day: %d calls, want 4", n)
	}
}

func TestPrivacyReviewFindingsNoted(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.answer("alpha", "1", `notes.md@1a2b3c4:12: account: looks like MATCHEDTEXT [0011aabb]
commit:9f9f9f9:3: person: a name [22334455]
old.txt@5555555:7: no longer at HEAD; the history still holds it [66778899]
privguard review: 2 suspicious line(s), named by a model that may be wrong.
`)
	r.tick()
	if len(r.notes) != 1 {
		t.Fatalf("notes = %v", r.notes)
	}
	want(t, r.notes[0], "alpha notes.md@1a2b3c4:12 account [0011aabb]", "alpha commit:9f9f9f9:3 person [22334455]", "alpha old.txt@5555555:7 history [66778899]")
	for _, s := range []string{r.notes[0], r.status()} {
		if strings.Contains(s, "MATCHEDTEXT") || strings.Contains(s, "a name") {
			t.Errorf("text beyond place and category: %q", s)
		}
	}
	want(t, r.status(), "发现 3 处")
}

func TestPrivacyReviewRetriesThenFails(t *testing.T) {
	for _, code := range []string{"3", "4"} {
		r := newRig(t, morning(10, 0))
		r.answer("alpha", code, "")
		r.tick()
		want(t, r.status(), "将重试")
		if len(r.notes) != 0 {
			t.Fatalf("noted before the last try: %v", r.notes)
		}
		r.tick() // too early
		if n := len(r.calls()); n != 2 {
			t.Fatalf("retried at once: %d calls", n)
		}
		for range 5 {
			r.clk.Advance(time.Hour)
			r.tick()
		}
		if n := len(r.calls()); n != 4 { // alpha three times, beta once
			t.Errorf("exit %s: %d calls, want 4", code, n)
		}
		want(t, r.status(), "失败", "alpha")
		if len(r.notes) != 1 || !strings.Contains(r.notes[0], "失败") || !strings.Contains(r.notes[0], "alpha") {
			t.Errorf("exit %s: notes = %v", code, r.notes)
		}
	}
}

func TestPrivacyReviewRetryRecovers(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.answer("alpha", "1", "x@1111111:1: other: r [0a0a0a0a]\nprivguard review: not finished: 2 block(s) left; run it again to go on\n")
	r.answer("beta", "4", "privguard review: not finished: big.bin is too large to read; look at it yourself\n")
	r.tick()
	r.answer("alpha", "0", "")
	r.answer("beta", "0", "")
	r.clk.Advance(time.Hour)
	r.tick()
	// What privguard says only once is kept, so the clean retry is not "clean".
	want(t, r.status(), "发现 1 处", "1 处未读全")
	if len(r.notes) != 1 {
		t.Fatalf("notes = %v", r.notes)
	}
	want(t, r.notes[0], "x@1111111:1", "beta big.bin")
}

func TestPrivacyReviewErrorsAreNotClean(t *testing.T) {
	for name, c := range map[string]struct{ code, out, wantIn string }{
		"usage error":       {"2", "", "退出码 2"},
		"unreadable exit 1": {"1", "something else\n", "无法解析"},
	} {
		r := newRig(t, morning(10, 0))
		r.answer("alpha", c.code, c.out)
		r.tick()
		want(t, r.status(), "失败", c.wantIn)
		if len(r.notes) != 1 || !strings.Contains(r.notes[0], c.wantIn) {
			t.Errorf("%s: notes = %v", name, r.notes)
		}
	}
}

func TestPrivacyReviewNeedsAStartingPoint(t *testing.T) {
	r := newRig(t, morning(10, 0))
	if err := os.Remove(filepath.Join(r.cfg.Home, "review", "alpha.json")); err != nil {
		t.Fatal(err)
	}
	r.tick()
	calls := r.calls()
	if len(calls) != 1 || !strings.Contains(calls[0], "/src/beta") {
		t.Fatalf("a repository without a starting point must not be read whole: %v", calls)
	}
	want(t, r.status(), "失败", "alpha", "尚无起点")
}

func TestPrivacyReviewNoRepositoriesIsNotClean(t *testing.T) {
	r := newRig(t, morning(10, 0))
	testkit.WriteFile(t, filepath.Join(r.cfg.Home, "config.toml"), "version = 1\n")
	r.tick()
	want(t, r.status(), "失败", "没有可复查的公开仓库")
}

// The lines privguard (338732d) prints for a part the model never answered
// about; every later run repeats them and exits 4 until it is dismissed.
const (
	skippedPart = "privguard review: not reviewed: a.go@0123456:3-9: the model command failed on it; " +
		"running again will not change that: look at it yourself, then review dismiss 0a1b2c3d\n"
	skippedMessage = "privguard review: not reviewed: commit:89abcde:1-2: the model's answer about it could not be used; " +
		"running again will not change that: look at it yourself, then review dismiss 4e5f6a7b\n"
)

// test:privacy-review-unreviewed-part (D-667): a part the model can never
// answer about ends the day without retries, is not shown as clean, and is
// told again the next day, places only.
func TestPrivacyReviewUnreviewedPart(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.answer("alpha", "4", skippedPart+skippedMessage)
	r.tick()
	if n := len(r.calls()); n != 2 || len(r.notes) != 1 {
		t.Fatalf("calls=%d notes=%q, want one run of each and one note", n, r.notes)
	}
	places := []string{"alpha a.go@0123456:3-9 [0a1b2c3d]", "alpha commit:89abcde:1-2 [4e5f6a7b]"}
	want(t, r.notes[0], append(places, "未复查 2 处")...)
	want(t, r.status(), append(places, "有内容未复查", "2 处未复查")...)
	for _, text := range []string{r.notes[0], r.status()} {
		if strings.Contains(text, "失败") || strings.Contains(text, "model") {
			t.Errorf("reported as a failure, or with privguard's text: %q", text)
		}
	}
	r.clk.Advance(2 * time.Hour)
	r.tick()
	if n := len(r.calls()); n != 2 {
		t.Errorf("retried the same day: %d calls", n)
	}
	r.clk.Advance(24 * time.Hour)
	r.tick()
	if n := len(r.calls()); n != 4 || len(r.notes) != 2 {
		t.Fatalf("next day: calls=%d notes=%q", n, r.notes)
	}
	want(t, r.notes[1], places...)
}

// test:privacy-review-unreviewed-with-blocks-left (D-667): while blocks are
// left the run is still resumed, and an open finding does not hide the part
// that was not reviewed.
func TestPrivacyReviewUnreviewedWithBlocksLeft(t *testing.T) {
	r := newRig(t, morning(10, 0))
	r.answer("alpha", "4", skippedPart+"privguard review: not finished: 2 block(s) left; run it again to go on\n")
	r.answer("beta", "1", "b.go@0123456:5: person: names a person [11223344]\n"+skippedMessage)
	r.tick()
	want(t, r.status(), "未完成（第 1/3 次），将重试")
	r.answer("alpha", "4", skippedPart)
	r.clk.Advance(time.Hour)
	r.tick()
	if calls := r.calls(); len(calls) != 3 || !strings.Contains(calls[2], "/src/alpha") || len(r.notes) != 1 {
		t.Fatalf("calls=%v notes=%q, want only alpha again and one note", calls, r.notes)
	}
	want(t, r.notes[0], "alpha a.go@0123456:3-9", "beta commit:89abcde:1-2", "beta b.go@0123456:5 person [11223344]")
}

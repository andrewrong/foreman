package digest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type rig struct {
	t    *testing.T
	clk  *clock.Fake
	d    *Digester
	sent []string
	dir  string
	st   *sqlite.Stores
}

// newRig opens real stores in a temp dir; the clock starts at 2026-12-02
// 08:55 in a zone eight hours ahead of UTC.
func newRig(t *testing.T, dir string) *rig {
	t.Helper()
	loc := time.FixedZone("project", 8*3600)
	if dir == "" {
		dir = t.TempDir()
	}
	r := &rig{t: t, dir: dir, clk: clock.NewFake(time.Date(2026, 12, 2, 8, 55, 0, 0, loc))}
	r.reopen()
	t.Cleanup(func() { _ = r.st.Close() })
	return r
}

// reopen closes and reopens the stores and builds a new Digester, the way a
// daemon restart does; the clock stays.
func (r *rig) reopen() {
	r.t.Helper()
	s, err := sqlite.Open(context.Background(), r.dir, r.clk)
	if err != nil {
		r.t.Fatalf("open stores: %v", err)
	}
	r.st = s
	r.d = &Digester{Work: s.Work, Global: s.Global, Clock: r.clk, Loc: time.FixedZone("project", 8*3600),
		Projects: []string{"demo"}, Send: func(_ context.Context, text string) error { r.sent = append(r.sent, text); return nil }}
}

func (r *rig) tick() bool {
	r.t.Helper()
	sent, err := r.d.Tick(context.Background())
	if err != nil {
		r.t.Fatalf("tick: %v", err)
	}
	return sent
}

func TestDigestSendsAtNineOnceAcrossRestart(t *testing.T) {
	r := newRig(t, "")
	if r.tick() {
		t.Fatal("sent at 08:55, before 09:00 local time")
	}
	r.clk.Advance(5 * time.Minute) // 09:00 in the project zone, 01:00 UTC
	if !r.tick() || len(r.sent) != 1 {
		t.Fatalf("not sent at 09:00 (sent %d)", len(r.sent))
	}
	r.clk.Advance(3 * time.Hour)
	if r.tick() {
		t.Fatal("a second digest on the same local date")
	}
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}
	r.reopen() // daemon restart: only the persisted date remains
	if r.tick() {
		t.Fatal("the digest was repeated after a restart")
	}
	r.clk.Advance(24 * time.Hour)
	if !r.tick() || len(r.sent) != 2 {
		t.Fatalf("no digest the next day (sent %d)", len(r.sent))
	}
}

func TestDigestWaitsOutQuietWindow(t *testing.T) {
	r := newRig(t, "")
	quietUntil := time.Date(2026, 12, 2, 10, 0, 0, 0, time.FixedZone("project", 8*3600))
	r.d.Quiet = func(at time.Time) bool { return at.Before(quietUntil) }
	r.clk.Advance(5 * time.Minute)
	if r.tick() {
		t.Fatal("sent inside the quiet window")
	}
	r.clk.Advance(30 * time.Minute)
	if r.tick() {
		t.Fatal("sent inside the quiet window, 09:35")
	}
	r.clk.Advance(30 * time.Minute) // 10:05
	if !r.tick() || len(r.sent) != 1 {
		t.Fatalf("not sent once the window ended (sent %d)", len(r.sent))
	}
}

func TestDigestRetriesFailedSendLater(t *testing.T) {
	r := newRig(t, "")
	fail := true
	r.d.Send = func(_ context.Context, text string) error {
		if fail {
			return errors.New("telegram down")
		}
		r.sent = append(r.sent, text)
		return nil
	}
	r.clk.Advance(5 * time.Minute)
	if _, err := r.d.Tick(context.Background()); err == nil {
		t.Fatal("a failed send was not reported")
	}
	fail = false
	if r.tick() {
		t.Fatal("retried at once instead of backing off")
	}
	r.clk.Advance(retryAfter)
	if !r.tick() || len(r.sent) != 1 {
		t.Fatalf("not retried after the back-off (sent %d)", len(r.sent))
	}
}

func TestDigestRefusesToSendWhenRedactionFails(t *testing.T) {
	r := newRig(t, "")
	r.d.Redact = func(string) (string, int, error) { return "", 0, errors.New("terms unreadable") }
	r.clk.Advance(5 * time.Minute)
	if _, err := r.d.Tick(context.Background()); err == nil || len(r.sent) != 0 {
		t.Fatalf("sent without redaction: err %v, sent %d", err, len(r.sent))
	}
}

func TestDigestSectionsAreCapped(t *testing.T) {
	var items []Item
	for i := 0; i < MaxPerSection+3; i++ {
		items = append(items, Item{ID: "R-demo-" + string(rune('1'+i)), Title: "task", Phase: "building"})
	}
	var b strings.Builder
	projectText(&b, &Facts{Project: "demo", Active: items})
	out := b.String()
	if !strings.Contains(out, "进行中（8）") || !strings.Contains(out, "另有 3 项未列出") {
		t.Fatalf("a cut section must show its size and how many were left out:\n%s", out)
	}
	if n := strings.Count(out, "    · R-demo-"); n != MaxPerSection {
		t.Fatalf("listed %d items, want %d", n, MaxPerSection)
	}
	long := clip(strings.Repeat("一行内容\n", 2000))
	if r := []rune(long); len(r) > maxRunes+40 || !strings.Contains(long, "未列出") {
		t.Fatalf("message not clipped: %d runes", len(r))
	}
}

// D-143: the digest says "plan.md 落后 N 次合并" and lists drift only when
// there is something to say; a current plan adds no section.
func TestDigestReportsDocLagAndDrift(t *testing.T) {
	r := newRig(t, "")
	r.clk.Advance(5 * time.Minute)
	build := func(s *DocStatus) string {
		t.Helper()
		r.d.Docs = func(context.Context) *DocStatus { return s }
		out, err := r.d.Build(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := build(&DocStatus{}); strings.Contains(out, "文档") {
		t.Fatalf("a current plan must add nothing:\n%s", out)
	}
	if out := build(nil); strings.Contains(out, "文档") {
		t.Fatalf("no reading must add nothing:\n%s", out)
	}
	out := build(&DocStatus{Lag: 7, Drift: []string{"spec/design/x.yaml:3: cited path internal/gone does not exist"}})
	for _, want := range []string{"plan.md 落后 7 次合并", "文档与代码脱节（1）", "internal/gone does not exist"} {
		if !strings.Contains(out, want) {
			t.Errorf("digest lacks %q:\n%s", want, out)
		}
	}
	if out = build(&DocStatus{Drift: []string{"a"}}); strings.Contains(out, "落后") {
		t.Fatalf("lag line shown with no lag:\n%s", out)
	}
}

// D-138 2: a requirement that waits for a foreman fix is listed with the
// session's reason, in a section of its own.
func TestDigestListsForemanHeldRequirements(t *testing.T) {
	var b strings.Builder
	projectText(&b, &Facts{Project: "demo", Held: []Wait{{ReqID: "R-demo-3", Text: "CI reads a PR body line foreman does not write"}, {ReqID: "R-demo-4"}}})
	out := b.String()
	for _, want := range []string{"R-demo-3 CI reads a PR body line", "R-demo-4\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("digest lacks %q:\n%s", want, out)
		}
	}
}

// D-144: a technical hold (H5, H7) is listed in one line, no options, capped
// like the other sections; the records side is TestDailyDigestFromRecords.
func TestDigestListsTechnicalHolds(t *testing.T) {
	var holds []DevHold
	for i := 0; i < MaxPerSection+2; i++ {
		holds = append(holds, DevHold{ReqID: "R-demo-" + string(rune('1'+i)), H: "H7", At: "11-30 18:38"})
	}
	holds[0] = DevHold{ReqID: "R-demo-1", H: "H5", Where: "S8 CI", At: "18:38"}
	var b strings.Builder
	projectText(&b, &Facts{Project: "demo", DevHolds: holds})
	out := b.String()
	for _, want := range []string{"开发会话处理中：R-demo-1 卡在 S8 CI（H5，自 18:38）", "R-demo-2 卡住（H7，自 11-30 18:38）", "另有 2 项未列出"} {
		if !strings.Contains(out, want) {
			t.Errorf("digest lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "开发会话处理中：R-demo-"); n != MaxPerSection {
		t.Errorf("listed %d holds, want %d:\n%s", n, MaxPerSection, out)
	}
}

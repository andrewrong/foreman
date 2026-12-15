package bpfault

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	api "github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/report/livetrack"
)

// TestFaultHandoffBelongsToDevSession: a requirement handed off because
// foreman's own machinery keeps failing tells the owner what broke and that
// there is nothing to do, and shows as the dev session's, not as the owner's
// decision (D-368).
func TestFaultHandoffBelongsToDevSession(t *testing.T) {
	t.Parallel()
	f, a, clk, _ := HandOffOnFault(t, NewScriptQueue(t))
	// the third infra event with the same text is the last: the cap needs five
	if got := BpField(t, a, "$.counters.infra"); got != "2" {
		t.Errorf("%s infra retries before the hand-off, want 2", got)
	}

	var msg, ask string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'outcome_handoff'`, &msg)
	Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &ask)
	v, err := livetrack.Load(context.Background(), a.Stores.Work, "R-m1")
	if err != nil {
		t.Fatal(err)
	}
	card := livetrack.Render(v, clk.Now(), time.UTC)
	for name, s := range map[string]string{"notice": msg, "ask": ask, "card": card} {
		if !strings.Contains(s, "foreman 自身故障") || !strings.Contains(s, "开发会话处理中") {
			t.Errorf("%s does not say it is foreman's fault, handled by the dev session: %s", name, s)
		}
		for _, bad := range []string{"需要你决定", "需要你选择", "需你选择", "点“重试”"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s asks the owner to decide (%q): %s", name, bad, s)
			}
		}
	}
	if !strings.Contains(msg, "无需操作") {
		t.Errorf("notice does not say there is nothing to do: %s", msg)
	}
	if v.Kind != "dev_session" || !strings.Contains(v.Next, "foreman continue R-m1") {
		t.Errorf("verdict %s %q, want dev_session with the CLI still named", v.Kind, v.Next)
	}

	var status strings.Builder
	if err := client.Status(context.Background(), f.Home, clk, time.UTC, func(int, string) bool { return false }, &status); err != nil {
		t.Fatal(err)
	}
	owner, dev, found := strings.Cut(status.String(), "等待开发会话")
	if !found || !strings.Contains(dev, "foreman 自身故障") || strings.Contains(owner, "foreman 自身故障") || !strings.Contains(owner, "waiting on owner (0)") {
		t.Errorf("status does not list the fault under the dev session only:\n%s", status.String())
	}

	if _, err := a.Cancel(context.Background(), "R-m1"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if got := BpField(t, a, "$.state"); got != "dropped" {
		t.Errorf("state %q after cancel, want dropped", got)
	}
}

// TestFaultHandoffResumedByNewRelease: a restart with another release takes a
// requirement that foreman's own failure handed off up again, without anybody
// answering, and it goes on to done (D-368).
func TestFaultHandoffResumedByNewRelease(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	f, a, clk, cfg := HandOffOnFault(t, q)
	Back(t, f)

	b := Restart(t, a, &cfg, "v1")
	for i := 0; i < 5; i++ {
		if err := BpTick(t, b, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if got := BpField(t, b, "$.state"); got != "handed_off" {
		t.Fatalf("state %q after a restart of the same release, want handed_off", got)
	}

	q.Push(api.RoleCoder, CoderCommits("implement Sum again", OkFiles()))
	c := Restart(t, b, &cfg, "v2")
	DriveBlueprint(t, c, clk, 160, "done")
}

// TestFaultHandoffSameErrorStaysWithDevSession: each release tries once; the
// same error coming back is said so and left to the dev session, whose
// continue still works (D-368).
func TestFaultHandoffSameErrorStaysWithDevSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	f, a, clk, cfg := HandOffOnFault(t, q)
	Back(t, f)

	q.Push(api.RoleCoder, CoderCommits("implement Sum again", OkFiles()))
	b := Restart(t, a, &cfg, "v2")
	DriveBlueprint(t, b, clk, 40, "coding")
	BreakRemote(t, f)
	TickToHandoff(t, b, clk)
	var msg string
	Query(t, b, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'outcome_handoff' ORDER BY id DESC LIMIT 1`, &msg)
	if !strings.Contains(msg, "新版本上仍是同一个 foreman 故障") || !strings.Contains(msg, "无需操作") {
		t.Fatalf("notice does not say the new release hits the same fault: %s", msg)
	}

	Back(t, f)
	c := Restart(t, b, &cfg, "v2")
	for i := 0; i < 5; i++ {
		if err := BpTick(t, c, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if got := BpField(t, c, "$.state"); got != "handed_off" {
		t.Fatalf("state %q: a release resumes once, want handed_off", got)
	}
	if _, err := c.Resume(context.Background(), "R-m1", ""); err != nil {
		t.Fatalf("continue: %v", err)
	}
	if got := BpField(t, c, "$.state"); got == "handed_off" {
		t.Fatal("continue did not take it up")
	}
}

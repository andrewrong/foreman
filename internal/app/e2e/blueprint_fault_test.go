package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	api "github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/resource/ledger"
)

// TestFaultHandoffBelongsToDevSession: a requirement handed off because
// foreman's own machinery keeps failing tells the owner what broke and that
// there is nothing to do, and shows as the dev session's, not as the owner's
// decision (D-368).
func TestFaultHandoffBelongsToDevSession(t *testing.T) {
	t.Parallel()
	f, a, clk, _ := handOffOnFault(t, NewScriptQueue(t))
	// the third infra event with the same text is the last: the cap needs five
	if got := bpField(t, a, "$.counters.infra"); got != "2" {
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
	if got := bpField(t, a, "$.state"); got != "dropped" {
		t.Errorf("state %q after cancel, want dropped", got)
	}
}

// TestFaultHandoffResumedByNewRelease: a restart with another release takes a
// requirement that foreman's own failure handed off up again, without anybody
// answering, and it goes on to done (D-368).
func TestFaultHandoffResumedByNewRelease(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	f, a, clk, cfg := handOffOnFault(t, q)
	back(t, f)

	b := restart(t, a, &cfg, "v1")
	for i := 0; i < 5; i++ {
		if err := bpTick(t, b, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if got := bpField(t, b, "$.state"); got != "handed_off" {
		t.Fatalf("state %q after a restart of the same release, want handed_off", got)
	}

	q.Push(api.RoleCoder, CoderCommits("implement Sum again", OkFiles()))
	c := restart(t, b, &cfg, "v2")
	driveBlueprint(t, c, clk, 160, "done")
}

// TestFaultHandoffSameErrorStaysWithDevSession: each release tries once; the
// same error coming back is said so and left to the dev session, whose
// continue still works (D-368).
func TestFaultHandoffSameErrorStaysWithDevSession(t *testing.T) {
	t.Parallel()
	q := NewScriptQueue(t)
	f, a, clk, cfg := handOffOnFault(t, q)
	back(t, f)

	q.Push(api.RoleCoder, CoderCommits("implement Sum again", OkFiles()))
	b := restart(t, a, &cfg, "v2")
	driveBlueprint(t, b, clk, 40, "coding")
	breakRemote(t, f)
	tickToHandoff(t, b, clk)
	var msg string
	Query(t, b, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'outcome_handoff' ORDER BY id DESC LIMIT 1`, &msg)
	if !strings.Contains(msg, "新版本上仍是同一个 foreman 故障") || !strings.Contains(msg, "无需操作") {
		t.Fatalf("notice does not say the new release hits the same fault: %s", msg)
	}

	back(t, f)
	c := restart(t, b, &cfg, "v2")
	for i := 0; i < 5; i++ {
		if err := bpTick(t, c, clk, true); err != nil {
			t.Fatal(err)
		}
	}
	if got := bpField(t, c, "$.state"); got != "handed_off" {
		t.Fatalf("state %q: a release resumes once, want handed_off", got)
	}
	if _, err := c.Resume(context.Background(), "R-m1"); err != nil {
		t.Fatalf("continue: %v", err)
	}
	if got := bpField(t, c, "$.state"); got == "handed_off" {
		t.Fatal("continue did not take it up")
	}
}

// handOffOnFault runs a requirement into coding, takes the remote away and
// ticks until foreman gives up.
func handOffOnFault(t *testing.T, q *ScriptQueue) (*Fixture, *app.App, *clock.Fake, app.Config) {
	t.Helper()
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	f, a, clk, cfg := worldTuned(t, q, func(c *app.Config) { c.Release = "v1" })
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 10, "coding")
	breakRemote(t, f)
	tickToHandoff(t, a, clk)
	return f, a, clk, cfg
}

func breakRemote(t *testing.T, f *Fixture) {
	t.Helper()
	if err := os.Rename(f.Remote, f.Remote+".away"); err != nil {
		t.Fatal(err)
	}
}

func back(t *testing.T, f *Fixture) {
	t.Helper()
	if err := os.Rename(f.Remote+".away", f.Remote); err != nil {
		t.Fatal(err)
	}
}

func tickToHandoff(t *testing.T, a *app.App, clk *clock.Fake) {
	t.Helper()
	for i := 0; i < 40 && bpField(t, a, "$.state") != "handed_off"; i++ {
		clk.Advance(31 * time.Minute)
		_, _ = a.Sched.Tick(context.Background())
		a.Sched.WaitSessions()
	}
	if got := bpField(t, a, "$.state"); got != "handed_off" {
		t.Fatalf("state %q, want handed_off", got)
	}
}

// restart closes the daemon and composes it again as the given release.
func restart(t *testing.T, a *app.App, cfg *app.Config, release string) *app.App {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Ledger, cfg.Release = ledger.New(), release
	b, err := app.Compose(context.Background(), *cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

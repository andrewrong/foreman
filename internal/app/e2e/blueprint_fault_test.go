package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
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
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	f, a, clk, _ := worldTuned(t, q, func(*app.Config) {})
	insertBlueprintReq(t, a)
	driveBlueprint(t, a, clk, 10, "coding")
	if err := os.Rename(f.Remote, f.Remote+".away"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40 && bpField(t, a, "$.state") != "handed_off"; i++ {
		clk.Advance(31 * time.Minute)
		_, _ = a.Sched.Tick(context.Background())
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
}

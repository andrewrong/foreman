package loop

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// The running daemon probes the sandbox once a day and tells the owner when it
// cannot, here because no srt is configured; `foreman status` shows it (D-719).
// test:sandbox-probe-daily-loop
func TestSandboxProbeDailyLoop(t *testing.T) {
	s := NewScenarioTuned(t, NoSeed, func(c *app.Config) { c.PrivacyReview = schema.PrivacyReview{At: "00:00"} })
	sv := Serve(t, s.App, s.Cfg, s.Clk, time.Hour, nil)
	<-sv.Ticks
	sv.Stop() // waits for the probe
	lines := s.App.StatusViews(s.Cfg, s.Cfg.Home).Privacy()
	if got := strings.Join(lines, "\n"); !strings.Contains(got, "沙箱探测") || !strings.Contains(got, "未配置 sandbox.srt_path") {
		t.Errorf("status = %q", got)
	}
	notices, err := ask.Store{DB: s.App.Stores.Work, Clock: s.Clk}.Notices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	for _, n := range notices {
		if strings.Contains(n.Msg, "沙箱探测未通过") {
			told = append(told, n.Msg)
		}
	}
	if len(told) != 1 {
		t.Errorf("alerts = %q", told)
	}
}

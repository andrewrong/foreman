package toolcheck

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

type noToolchain struct{}

func (noToolchain) Toolchain(context.Context, string) (launch.Toolchain, error) {
	return launch.Toolchain{}, nil
}

// A project that uses just without declaring it is reported; when its
// mise.toml lands on the default branch the next warm-up recomputes the
// report from the new head and the tool is no longer undeclared (D-383).
func TestToolcheckFollowsDefaultBranch(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	report := policy.NewToolReport(slog.New(slog.DiscardHandler))
	cfg.ToolReport, cfg.Toolchain = report, noToolchain{}
	f.PushMain(map[string]string{"justfile": "test:\n\techo ok\n"}, "project uses just")
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	a.WarmCache(context.Background(), cfg)
	id := a.Projects[0].ProjectID
	has := func() bool {
		for _, u := range report.Undeclared(id) {
			if u.Tool == "just" {
				return true
			}
		}
		return false
	}
	if !has() {
		t.Fatalf("just not reported undeclared: %+v", report.Undeclared(id))
	}
	f.PushMain(map[string]string{"mise.toml": "[tools]\njust = \"1\"\n"}, "declare just")
	a.WarmCache(context.Background(), cfg)
	if has() {
		t.Fatalf("just still undeclared after mise.toml reached the default branch: %+v", report.Undeclared(id))
	}
}

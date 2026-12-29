package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// test:rehearsal-ignores-setup-go-settings (D-681): a setup-go step whose
// go-version differs from go.mod and turns the cache off does not fail the
// rehearsal's CI stage, and neither the report nor status names OB-20.
func TestRehearsalIgnoresSetupGoSettings(t *testing.T) {
	t.Parallel()
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	f := kit.NewFixture(t)
	gh, url := kit.NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	gh.Workflows = map[string]string{"ci.yml": "on:\n  pull_request:\njobs:\n  t:\n    steps:\n" +
		"      - uses: actions/setup-go@v5\n        with:\n          go-version: \"1.19\"\n          cache: false\n"}
	cfg := f.Config(clock.NewFake(time.Unix(1_800_000_000, 0)), url, nil)
	cfg.ScriptFor, cfg.Profiles = (&kit.ScriptQueue{}).Pick, profiles
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	f.PushMain(map[string]string{"go.mod": kit.GoMod + "\ntoolchain go1.21.3\n"}, "pin the toolchain")
	head := f.RemoteSHA("refs/heads/" + f.TargetName())
	gh.Set(func() { h := gh.Head(head); h.Fixed, h.Phase = true, 1 })
	report, err := a.OnboardRehearse(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	checked, err := a.OnboardCommand(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report, "[通过] CI 检查") {
		t.Errorf("the CI stage must pass:\n%s", report)
	}
	if all := checked + strings.Join(a.OnboardLines(), "\n"); strings.Contains(all, "OB-20") || strings.Contains(all, "setup-go") {
		t.Errorf("setup-go advice is still shown:\n%s", all)
	}
}

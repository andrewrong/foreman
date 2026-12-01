package retry

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The two lines the coder invented in R-optdesk-56 (live).
const inventedMise = "[tools]\n" +
	"\"github:fe3dback/go-arch-lint\" = \"1.19.1\"\n" +
	"\"github:atombender/go-jsonschema\" = \"0.16.0\"\n"

// declaredToolchain stands in for mise: a directory whose mise.toml declares an
// uninstalled tool does not resolve; with onL0 the L0 checkout fails whatever
// it declares. The real source runs mise outside the sandbox; the error shape
// is the same.
type declaredToolchain struct{ onL0 bool }

func (d declaredToolchain) Toolchain(_ context.Context, dir string) (launch.Toolchain, error) {
	raw, _ := os.ReadFile(filepath.Join(dir, "mise.toml"))
	if strings.Contains(string(raw), "go-arch-lint") || (d.onL0 && filepath.Base(dir) == "l0") {
		return launch.Toolchain{}, fmt.Errorf("%w: github:fe3dback/go-arch-lint@1.19.1 is declared in mise.toml but not installed; run `mise install` and retry (foremand does not install tools, D-085)", launch.ErrToolchain)
	}
	return launch.Toolchain{}, nil
}

// seedChange is the fast-lane requirement of Seed whose spec.change spells out
// the mise.toml lines (D-182).
func seedChange(t *testing.T, a *app.App, clk clock.Clock) {
	t.Helper()
	ctx := context.Background()
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints",
			Change: []string{"mise.toml: add \"github:fe3dback/go-arch-lint\" = \"1.19.1\" under [tools]", "sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "grep go-arch-lint mise.toml; go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	for _, s := range []model.Step{
		{ReqID: ReqID, Type: model.StepBuild, Goal: "implement Sum", Acceptance: []string{"A1"}, Touches: []string{"root"}},
		{ReqID: ReqID, Type: model.StepIntegrate, Goal: "integrate " + ReqID, Acceptance: []string{"A1"}, Touches: []string{"root"},
			DependsOn: []string{Step1}},
	} {
		if err := state.InsertStep(ctx, a.Stores.Work, clk, s); err != nil {
			t.Fatal(err)
		}
	}
}

// test:toolchain-edit-by-step-goes-back-to-coder (D-182, D-183): a size-s
// requirement's coder context carries spec.change and the verify detail; a step
// whose own mise.toml declares an uninstalled tool ends its check as check_fail
// with the error text, and the next coder Run starts on the base toolchain and
// sees that text; the same error with no mise.toml edit holds the step (H7)
// and keeps the error text.
func TestToolchainEditByStepGoesBackToCoder(t *testing.T) {
	t.Parallel()
	t.Run("own edit", func(t *testing.T) {
		t.Parallel()
		s := NewScenarioTuned(t, seedChange, func(c *app.Config) { c.Toolchain = declaredToolchain{} })
		first := OkFiles()
		first["mise.toml"] = inventedMise
		s.Q.Push("coder", CoderCommits("declare the tools", first))
		s.Q.Push("coder", CoderCommits("drop the tools", map[string]string{"mise.toml": "[tools]\n"}))
		s.Until(60, "second coder run ended", func() bool {
			rs := s.RunsOf("coder")
			return len(rs) >= 2 && rs[1].Status == "ended"
		})
		rs := s.RunsOf("coder")
		one := s.RawContext(rs[0].ID)
		for _, want := range []string{"Change:", "mise.toml: add \"github:fe3dback/go-arch-lint\" = \"1.19.1\"", "verify (test): grep go-arch-lint mise.toml; go test ./..."} {
			if !strings.Contains(one, want) {
				t.Errorf("the first coder context lacks %q:\n%s", want, one)
			}
		}
		if s.Count("S97") != 0 {
			t.Fatalf("rows %v: the step's own toolchain edit became needs_action", s.Rows)
		}
		two := s.RawContext(rs[1].ID)
		for _, want := range []string{"go-arch-lint@1.19.1 is declared in mise.toml but not installed", "foremand does not install tools", "access_request"} {
			if !strings.Contains(two, want) {
				t.Errorf("the second coder context lacks %q:\n%s", want, two)
			}
		}
		if rs[1].Outcome != "ok" {
			t.Errorf("second coder run outcome %q", rs[1].Outcome)
		}
	})
	t.Run("config not edited", func(t *testing.T) {
		t.Parallel()
		s := NewScenarioTuned(t, seedChange, func(c *app.Config) { c.Toolchain = declaredToolchain{onL0: true} })
		s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
		s.Until(40, "hold", func() bool { _, _, reason := s.StepPos(Step1); return reason == "hold" })
		if s.Count("S97") != 1 {
			t.Errorf("rows %v: want one needs_action row", s.Rows)
		}
		var what string
		Query(t, s.App, `SELECT what FROM asks WHERE h_item = 'H7'`, &what)
		if !strings.Contains(what, "go-arch-lint@1.19.1 is declared in mise.toml but not installed") {
			t.Errorf("the hold ask lacks the toolchain error text: %q", what)
		}
	})
}

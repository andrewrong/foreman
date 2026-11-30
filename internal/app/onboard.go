package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// Project onboarding, privacy part (OB-4..OB-8, D-127, D-133): the wiring.
// The checks and their record are internal/pipeline/recover's.

// ProjectTermsPath is config/projects/<project>.terms.txt (D-127 2).
func ProjectTermsPath(home, project string) string {
	return filepath.Join(home, schema.Dir, schema.ProjectsDir, project+schema.ProjectTermsSuffix)
}

// onboardTarget builds the check target of one project over its mirror.
func (a *App) onboardTarget(home, name string, repo ops.Repo, m *session.Mirror, tracking bool) recover.ObTarget {
	call := ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: name, Role: "foreman"}}
	return recover.ObTarget{
		Project: name, Tracking: tracking, GlobalTerms: TermsPath(home), ProjectTerms: ProjectTermsPath(home, name),
		Workflows: func(ctx context.Context) (map[string]string, error) {
			branch, err := m.DefaultBranch(ctx)
			if err != nil {
				return nil, err
			}
			return a.Ops.WorkflowsRead(ctx, call, repo, branch)
		},
		Scan: func(ctx context.Context, terms []string) (privguard.Baseline, error) {
			_ = m.Update(ctx) // best effort: without it the scan reads the mirror as it is
			branch, err := m.DefaultBranch(ctx)
			if err != nil {
				return privguard.Baseline{}, err
			}
			sha, err := m.BranchSHA(ctx, branch)
			if err != nil {
				return privguard.Baseline{}, err
			}
			return privguard.ScanTree(ctx, m.Dir, sha, terms)
		},
	}
}

// wireOnboarding builds the targets of every project, served and tracked.
func (a *App) wireOnboarding(cfg Config) {
	a.obTargets = map[string]recover.ObTarget{}
	for _, p := range a.Projects {
		a.obTargets[p.ProjectID] = a.onboardTarget(cfg.Home, p.ProjectID, p.Repo, p.Mirror, false)
	}
	for _, t := range a.Tracked {
		a.obTargets[t.Name] = a.onboardTarget(cfg.Home, t.Name, t.Repo, t.Mirror, true)
	}
}

// CheckOnboarding runs the privacy checks of every project once. A record
// that cannot be written is logged; the result in memory still decides.
func (a *App) CheckOnboarding(ctx context.Context) {
	for _, n := range a.onboardNames() {
		a.checkOne(ctx, n)
	}
}

func (a *App) checkOne(ctx context.Context, name string) (string, error) {
	t, ok := a.obTargets[name]
	if !ok {
		return "", fmt.Errorf("项目 %q 不存在（config/projects/ 里没有它）", name)
	}
	if _, err := a.Onboard.Check(ctx, t); err != nil && a.log != nil {
		a.log.Warn("onboarding: record not saved: " + err.Error())
	}
	return a.Onboard.Report(name), nil
}

func (a *App) onboardNames() []string {
	var out []string
	for n := range a.obTargets {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// OnboardCommand is `foreman onboard <project>`: it runs the checks now and
// returns the report by OB id (server.Source.Onboard).
func (a *App) OnboardCommand(ctx context.Context, project string) (string, error) {
	if a.Onboard == nil {
		return "", errors.New("接入检查未启用")
	}
	return a.checkOne(ctx, project)
}

// OnboardLines are the failed or unconfirmed items for `foreman status`.
func (a *App) OnboardLines() []string {
	if a.Onboard == nil {
		return nil
	}
	return a.Onboard.Lines()
}

// startOnboardRecheck re-checks, in the background and one at a time, the
// projects that are due: a project that is not served soon after its last
// check, a served one once a day.
func (a *App) startOnboardRecheck(ctx context.Context, clk clock.Clock) {
	if a.Onboard == nil || !a.onboardBusy.CompareAndSwap(false, true) {
		return
	}
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.onboardBusy.Store(false)
		for _, n := range a.onboardNames() {
			if ctx.Err() != nil {
				return
			}
			if a.Onboard.Due(n, clk.Now()) {
				_, _ = a.checkOne(ctx, n)
			}
		}
	}()
}

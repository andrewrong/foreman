package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// Project onboarding, privacy part (OB-4..OB-8, D-127, D-133): the wiring.
// The checks and their record are internal/pipeline/recover's.

// ProjectTermsPath is config/projects/<project>.terms.txt (D-127 2).
func ProjectTermsPath(home, project string) string {
	return filepath.Join(home, schema.Dir, schema.ProjectsDir, project+schema.ProjectTermsSuffix)
}

// onboardTarget builds the check target of one project over its mirror.
func (a *App) onboardTarget(cfg Config, name string, repo ops.Repo, m *session.Mirror, p *Project, tracked string) onboard.ObTarget {
	home, tracking := cfg.Home, p == nil
	call := ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: name, Role: "foreman"}}
	rectify := ""
	if p != nil {
		rectify = p.rectifyUntil
	}
	return onboard.ObTarget{
		Project: name, Rehearse: true, ConfigHash: a.configHashFn(cfg, name), Tracking: tracking, RectifyUntil: rectify, GlobalTerms: TermsPath(home), ProjectTerms: ProjectTermsPath(home, name),
		Langs:   langProbe(cfg, m, p, tracked).Facts,
		Rectify: a.rectifyFn(name), NotifyMain: a.notifyMain(cfg.Clock), SessionEmail: cfg.SessionGit.Email,
		Protection: a.protectionFn(call, repo, m), TokenProbe: a.tokenProbe(call, repo),
		Workflows: func(ctx context.Context) (map[string]string, error) {
			branch, err := m.WorkBranch(ctx, tracked) // OB-7 reads the branch the project works on (D-145)
			if err != nil {
				return nil, err
			}
			return a.Ops.WorkflowsRead(ctx, call, repo, branch)
		},
		GoMod: func(ctx context.Context) (string, error) { // OB-20 reads go.mod on the same branch as OB-7 (D-352)
			branch, err := m.WorkBranch(ctx, tracked)
			if err != nil {
				return "", err
			}
			sha, err := m.BranchSHA(ctx, branch)
			if err != nil {
				return "", err
			}
			files, err := m.TreeFiles(ctx, sha)
			if err != nil || !slices.Contains(files, "go.mod") {
				return "", err
			}
			return m.Blob(ctx, sha, "go.mod")
		},
		CIGaps: func(ctx context.Context) (string, int, error) {
			s, ok := a.ciSource(cfg, name, repo, m)
			if !ok {
				return "", 0, nil
			}
			return a.CIKit.Check(ctx, s)
		},
		Scan: func(ctx context.Context, terms []string) (privguard.Baseline, error) {
			_ = m.Update(ctx) // best effort: without it the scan reads the mirror as it is
			branch, err := m.TargetBranch(ctx)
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
	a.Onboard, a.obTargets = &onboard.Onboarding{DB: a.Stores.Global, Clock: cfg.Clock}, map[string]onboard.ObTarget{}
	a.rehearseIn = a.rehearseInputs(cfg)
	for _, p := range a.Projects {
		a.obTargets[p.ProjectID] = a.onboardTarget(cfg, p.ProjectID, p.Repo, p.Mirror, p, "")
	}
	for _, t := range a.Tracked {
		a.obTargets[t.Name] = a.onboardTarget(cfg, t.Name, t.Repo, t.Mirror, nil, t.Branch)
	}
}

// CheckOnboarding runs the privacy checks of every project once. A record
// that cannot be written is logged; the result in memory still decides.
func (a *App) CheckOnboarding(ctx context.Context) {
	for _, n := range a.onboardNames() {
		a.checkOne(ctx, n, false)
	}
}

// checkOne runs the checks of one project; base also runs the base L0 of every
// language (OB-13), which only an explicit `foreman onboard` does.
func (a *App) checkOne(ctx context.Context, name string, base bool) (string, error) {
	t, ok := a.obTargets[name]
	if !ok {
		return "", fmt.Errorf("项目 %q 不存在（config/projects/ 里没有它）", name)
	}
	t.Base = base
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
	if a.rehearseIn == nil {
		return a.checkOne(ctx, project, true)
	}
	// The rehearsal runs first (D-425 3): its record is what S7 then reads.
	text, err := RehearseCommand(a.Onboard, a.rehearseIn)(ctx, project)
	if err != nil && text == "" {
		text = "接入演练未能运行：" + err.Error()
	}
	report, cerr := a.checkOne(ctx, project, false)
	if cerr != nil {
		return text, cerr
	}
	return text + "\n\n" + report, nil
}

// accepting is the intake gate (D-323): closed only for a project past its
// admission rectification deadline.
func (a *App) accepting(project string) (bool, string) {
	if a.Onboard == nil {
		return true, ""
	}
	return a.Onboard.Accepting(project)
}

// OnboardLines are the failed or unconfirmed items for `foreman status`.
func (a *App) OnboardLines() []string {
	if a.Onboard == nil {
		return nil
	}
	return a.Onboard.Lines()
}

// onboardParallel is how many projects the background pass checks at once
// (D-364): the checks of different projects are independent.
const onboardParallel = 4

// startOnboardRecheck checks, in the background, the projects that are due: a
// project never checked (the first pass after start, D-364), one that is not
// served soon after its last check, a served one once a day.
func (a *App) startOnboardRecheck(ctx context.Context) {
	if a.Onboard == nil || !a.onboardBusy.CompareAndSwap(false, true) {
		return
	}
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.onboardBusy.Store(false)
		a.Onboard.CheckDue(ctx, a.onboardNames(), onboardParallel, func(n string) { _, _ = a.checkOne(ctx, n, false) })
	}()
}

// langProbe gathers the language facts of a project's default branch (OB-9,
// OB-12, OB-13, OB-18; D-135); p is nil for a tracking-only project, which gets
// OB-18 only.
func langProbe(cfg Config, m *session.Mirror, p *Project, tracked string) onboard.LangProbe {
	pr := onboard.LangProbe{Tree: m, Profiles: cfg.Profiles, Tracking: p == nil}
	if p == nil {
		if tracked != "" { // D-149: a tracking-only project's languages are those of the branch it works on, like OB-7
			pr.Head = func(ctx context.Context) (string, error) { return m.BranchSHA(ctx, tracked) }
		}
		return pr
	}
	pr.ParseMise = launch.ParseMiseTools
	pr.CheckMise = func(ctx context.Context, body string) error {
		return launch.CheckMise(ctx, cfg.Toolchain, filepath.Join(cfg.Home, "githome"), body)
	}
	pr.CacheWarm = func(name string) bool { return launch.WarmCacheHas(p.CacheDir, name) }
	pr.WarmNotes = func() map[string]string { return launch.WarmNotes(p.CacheDir) }
	pr.GoBase = p.goBase
	pr.Hygiene = p.hygiene
	pr.Base = func(ctx context.Context, sha string, lp model.Profile, mise map[string]bool) (model.LangBase, bool) {
		return stagecheck.BaseLang(ctx, p.checkEnv, baseRequest(cfg, p, sha, lp, mise)), true
	}
	return pr
}

// baseRequest is the OB-13 run of one language of project p. The project is
// p's own: cfg is the daemon's config, whose Project is the first project's.
func baseRequest(cfg Config, p *Project, sha string, lp model.Profile, mise map[string]bool) stagecheck.BaseRequest {
	return stagecheck.BaseRequest{Head: sha, Home: cfg.Home, Project: p.ProjectID, Profile: lp, Others: otherProfiles(cfg.Profiles, lp.Lang), Override: p.override, Mise: mise}
}

// goBase is the go verdict of OB-13: the latest project health record (D-104),
// but only when it is of head sha under the current settings; an older record
// (a healthy project is re-checked once a day) says nothing about sha (D-201).
func (p *Project) goBase(sha string) (model.LangBase, bool) {
	if p.health == nil {
		return model.LangBase{}, false
	}
	r, ok := p.health.RecordAt(sha)
	if !ok {
		return model.LangBase{}, false
	}
	return model.LangBase{OK: r.OK, Detail: "项目体检在 " + short12(r.Head) + " " + strings.Join(r.Command, " ")}, true
}

// hygiene is the S2 verdict (D-323): the last project health record's failing
// tests, classified; unknown while the project was never checked.
func (p *Project) hygiene() model.Hygiene {
	if p.health == nil {
		return model.Hygiene{}
	}
	r := p.health.Last()
	if r == nil {
		return model.Hygiene{}
	}
	return r.Hygiene()
}

// rulesFor is sessionStage.rules of a project: the language rules of the files
// the step changed so far, else of the project's language roots (D-020).
func (a *App) rulesFor(cfg Config, p *Project) func(sched.SessionJob) []string {
	return func(job sched.SessionJob) []string {
		ctx, cancel := clock.WithTimeout(context.Background(), clock.Real(), 10*time.Second)
		defer cancel()
		changed, _ := p.Integ.PRFiles(ctx, integrate.StepRefPrefix+"steps/"+job.StepID)
		return ctxmd.LanguageRules(cfg.Profiles, a.Onboard.Roots(cfg.Project), changed)
	}
}

// otherProfiles are the profiles of the languages other than lang: the base
// run prepares their roots (task 375).
func otherProfiles(profiles []model.Profile, lang string) []model.Profile {
	return slices.DeleteFunc(slices.Clone(profiles), func(p model.Profile) bool { return p.Lang == lang })
}

// configHashFn is the hash of the project's configuration in force, read at
// each check (a config reload changes it); nil when the config is not live.
func (a *App) configHashFn(cfg Config, name string) func() string {
	if cfg.CILive == nil {
		return nil
	}
	return func() string { return rehearse.ConfigHash(cfg.CILive(name)) }
}

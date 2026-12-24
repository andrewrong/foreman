package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/resource/gate"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// `foreman onboard rehearse <project>` (D-425): the rehearsal over the
// project's mirror, recorded for admission item S7.

// RehearseCommand runs the rehearsal of a project from its inputs, records the
// outcome in ob (S7 reads it) and returns the Chinese report.
func RehearseCommand(ob *onboard.Onboarding, inputs func(ctx context.Context, project string) (rehearse.Inputs, error)) func(context.Context, string) (string, error) {
	return func(ctx context.Context, project string) (string, error) {
		in, err := inputs(ctx, project)
		if err != nil {
			return "", err
		}
		rep := rehearse.Run(ctx, in)
		text := rep.Text()
		if err := ob.RecordRehearsal(ctx, project, rep.Passed(), text, in.BaseSHA, in.ConfigHash); err != nil {
			return text, fmt.Errorf("演练结果未能记录：%w", err)
		}
		return text, nil
	}
}

// OnboardRehearse is server.Source.Rehearse.
func (a *App) OnboardRehearse(ctx context.Context, project string) (string, error) {
	if a.Onboard == nil || a.rehearseIn == nil {
		return "", errors.New("接入演练未启用")
	}
	return RehearseCommand(a.Onboard, a.rehearseIn)(ctx, project)
}

// rehearseInputs builds the live inputs of one project's rehearsal.
func (a *App) rehearseInputs(cfg Config) func(context.Context, string) (rehearse.Inputs, error) {
	return func(ctx context.Context, name string) (rehearse.Inputs, error) {
		var p *Project
		for _, c := range a.Projects {
			if c.ProjectID == name {
				p = c
			}
		}
		if p == nil {
			return rehearse.Inputs{}, fmt.Errorf("项目 %q 不存在或不是被服务的项目", name)
		}
		branch, sha, err := p.rehearsalHead(ctx, cfg)
		if err != nil {
			return rehearse.Inputs{}, err
		}
		terms, err := privguard.LoadTermsAll(TermsPath(cfg.Home), ProjectTermsPath(cfg.Home, name))
		if err != nil {
			return rehearse.Inputs{}, err
		}
		if _, err := a.checkOne(ctx, name, true); err != nil { // stage 1 is the pipeline's own base check
			return rehearse.Inputs{}, err
		}
		in := rehearse.Inputs{Project: name, Sources: []string{p.Mirror.Dir}, Branch: branch, Terms: terms, BaseSHA: sha,
			Acc: rehearse.DefaultAcc(), Override: p.override}
		in.Prepare = func(context.Context) rehearse.Step { return a.prepareStep(name) }
		if f, ok := a.Onboard.Item(name, "OB-20"); ok && f.Status != onboard.ObPass {
			in.CIFindings = []string{f.Detail}
		}
		if p.rehearsalL0 != nil { // D-464: L0 under the sandbox and access table of the self-check
			in.SandboxL0 = func(ctx context.Context) (stagecheck.Health, error) { return p.rehearsalL0(ctx, sha) }
		}
		in.CIState = func(ctx context.Context) (string, error) {
			call := ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: name, Role: "foreman"}}
			return a.Ops.CIProjectState(ctx, call, p.Repo, sha)
		}
		if cfg.CILive != nil {
			in.ConfigHash = rehearse.ConfigHash(cfg.CILive(name))
			in.L0 = rehearse.L0Lines(cfg.CILive(name).L0, cfg.CILive(name).CI)
		}
		all, err := services.Load(cfg.Home, filepath.Join(cfg.Home, "config", "services.toml"))
		if err != nil {
			return rehearse.Inputs{}, fmt.Errorf("services.toml：%w", err)
		}
		in.All = all
		for _, s := range all {
			if s.Repo == p.Repo.String() {
				in.Services = append(in.Services, s)
			}
		}
		return in, nil
	}
}

// rehearsalHead refreshes the mirror, warms the project cache at the default
// branch head (D-484) and returns the branch and head the rehearsal runs at.
func (p *Project) rehearsalHead(ctx context.Context, cfg Config) (branch, sha string, err error) {
	_ = p.Mirror.Update(ctx)
	if branch, err = p.Mirror.TargetBranch(ctx); err != nil {
		return "", "", err
	}
	if sha, err = p.Mirror.BranchSHA(ctx, branch); err != nil {
		return "", "", err
	}
	return branch, sha, p.warmForRehearsal(ctx, cfg)
}

// prepareStep is stage 1: the environment and base L0 items of the check that
// just ran (the same code path as the pipeline's).
func (a *App) prepareStep(name string) rehearse.Step {
	st := rehearse.Step{Stage: rehearse.StagePrepare, Name: "环境准备与基线 L0", OK: true}
	var bad []string
	for _, id := range []string{"OB-12", "OB-13"} {
		if r, ok := a.Onboard.Item(name, id); ok && r.Status == onboard.ObFail {
			bad = append(bad, id+"："+r.Detail)
		}
	}
	if len(bad) > 0 {
		st.OK, st.Detail, st.Class = false, strings.Join(bad, "\n"), rehearse.ClassProject
	}
	return st
}

package app

import (
	"context"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/config/schema"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// pushGuard scans what a push would publish; without it Push sends nothing
// (D-126 1). The owner's global list must exist (D-662).
func (a *App) pushGuard(cfg Config) integrate.PushGuard {
	gate := privguard.PushGate{TermsPath: TermsPath(cfg.Home), ProjectTermsPath: ProjectTermsPath(cfg.Home, cfg.Project), OwnSecrets: cfg.OwnSecrets(), Warn: advisoryLogf(cfg), Approved: stages.LiveApprovedImages(cfg.CILive, cfg.Project)}
	proof := a.gateProof(cfg)
	proof.Pre = func() error { return schema.RequireGlobalTerms(cfg.Home) }
	return func(ctx context.Context, dir, base, head string) error {
		return proof.Scan(ctx, gate, strings.TrimPrefix(integrate.PushBranch(ctx), "foreman/"), "", dir, base, head)
	}
}

func (a *App) gateProof(cfg Config) stagecheck.GateProof {
	scanner := cfg.Leaks
	if scanner == nil {
		scanner = leaks.Scanner{Clean: &sync.Map{}}
	}
	return stagecheck.GateProof{Project: cfg.Project, RequireTerms: cfg.RequireTerms, Leaks: scanner, LeaksWaived: cfg.SecretScanWaive, Clock: cfg.Clock,
		Record: func(ctx context.Context, run stagecheck.GateRun) {
			stagecheck.RecordGateRun(ctx, a.Stores.Global, cfg.Logf, run)
		}}
}

// GateLines is the status section of the privacy gate, per served project.
func (a *App) GateLines() []string {
	var out []string
	for _, p := range a.Projects {
		out = append(out, stagecheck.GateLine(a.Stores.Global, p.ProjectID))
	}
	return out
}

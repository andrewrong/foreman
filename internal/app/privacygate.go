package app

import (
	"context"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/app/stages"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// pushGuard scans what a push would publish; without it Push sends nothing
// (D-126 1). The owner's global list must hold a word (D-708).
func (a *App) pushGuard(cfg Config) integrate.PushGuard {
	gate := privguard.PushGate{TermsPath: TermsPath(cfg.Home), ProjectTermsPath: ProjectTermsPath(cfg.Home, cfg.Project), OwnSecrets: cfg.OwnSecrets(), Warn: advisoryLogf(cfg), Approved: stages.LiveApprovedImages(cfg.CILive, cfg.Project)}
	proof := a.gateProof(cfg)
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
		Identities: []string{ident(foremanGit()), ident(cfg.SessionGit)},
		Record: func(ctx context.Context, run stagecheck.GateRun) {
			stagecheck.RecordGateRun(ctx, a.Stores.Global, cfg.Logf, run)
		}}
}

// foremanGit is who foreman's own commits are by.
func foremanGit() wsgit.Identity {
	return wsgit.Identity{Name: "foreman", Email: "foreman@users.noreply.example"}
}

func ident(i wsgit.Identity) string { return i.Name + " <" + i.Email + ">" }

// textChecker checks what is sent to GitHub as a pull request's title and body
// and as a merge message.
func (a *App) textChecker(cfg Config) privguard.Checker {
	terms := privguard.TermsChecker{Path: TermsPath(cfg.Home), ProjectPath: ProjectTermsPath(cfg.Home, cfg.Project), OwnSecrets: cfg.OwnSecrets()}
	if strings.TrimSpace(cfg.SecretScanWaive) != "" {
		return terms
	}
	scanner, ok := cfg.Leaks.(leaks.Scanner)
	if !ok {
		scanner = leaks.Scanner{}
	}
	return leaks.Checker{Inner: terms, Scanner: scanner}
}

// GateLines is the status section of the privacy gate, per served project.
func (a *App) GateLines() []string {
	var out []string
	for _, p := range a.Projects {
		out = append(out, stagecheck.GateLine(a.Stores.Global, p.ProjectID))
	}
	return out
}

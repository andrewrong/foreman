package app

import (
	"context"
	"fmt"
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
	var marks *leaks.MarkStore
	if a.Stores != nil {
		marks = a.marks()
	}
	return stagecheck.GateProof{Marks: marks, Project: cfg.Project, RequireTerms: cfg.RequireTerms, Leaks: scanner, LeaksWaived: cfg.SecretScanWaive, Clock: cfg.Clock,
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
// and as a merge message. Nothing is sent while the word lists cannot be used:
// privguard reads a missing list as no words (D-708).
func (a *App) textChecker(cfg Config) privguard.Checker {
	terms := privguard.TermsChecker{Path: TermsPath(cfg.Home), ProjectPath: ProjectTermsPath(cfg.Home, cfg.Project), OwnSecrets: cfg.OwnSecrets()}
	lists := privguard.PushGate{TermsPath: terms.Path, ProjectTermsPath: terms.ProjectPath, OwnSecrets: terms.OwnSecrets}
	checker := listedChecker{Checker: terms, lists: func() error { return integrate.GateLists(lists, cfg.Project) },
		marked: func(text string) error { return leaks.MarkedText(lists, text) }}
	if strings.TrimSpace(cfg.SecretScanWaive) != "" {
		return checker
	}
	scanner, ok := cfg.Leaks.(leaks.Scanner)
	if !ok {
		scanner = leaks.Scanner{Clean: &sync.Map{}}
	}
	return leaks.Checker{Inner: checker, Scanner: scanner}
}

// listedChecker is Checker behind the lists it needs; marked refuses what
// only a mark would let Checker pass (D-709).
type listedChecker struct {
	privguard.Checker
	lists  func() error
	marked func(string) error
}

func (c listedChecker) Check(text string) (out privguard.Checked, n int, err error) {
	if err := c.lists(); err != nil {
		return privguard.Checked{}, 0, err
	}
	err = leaks.Safely(func() (failed error) {
		if failed = c.marked(text); failed != nil {
			return fmt.Errorf("privacy gate: a marked line of the text matches, nothing sent: %w", failed)
		}
		out, n, failed = c.Checker.Check(text)
		return failed
	})
	return out, n, err
}

// marks is what the owner let through (D-709).
func (a *App) marks() *leaks.MarkStore { return &leaks.MarkStore{DB: a.Stores.Global} }

// GateLines is the status section of the privacy gate, per served project.
func (a *App) GateLines() []string {
	var out []string
	for _, p := range a.Projects {
		out = append(out, gateLine(stagecheck.GateLine(a.Stores.Global, p.ProjectID), p.leaksWaived))
		for _, l := range a.marks().Listing(p.ProjectID) {
			out = append(out, "  "+p.ProjectID+" 已放行："+l)
		}
	}
	return out
}

// gateLine adds that a project's second scanner is waived, so that a gate that
// is partly off is never silent (D-708).
func gateLine(line, waived string) string {
	if waived = strings.TrimSpace(waived); waived != "" {
		line += "；gitleaks 已豁免（secret_scan_waive：" + waived + "）"
	}
	return line
}

package app

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/report/digest"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/report/turns"
	"github.com/andrewrong/foreman/internal/spec/lint"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// TermsPath is the owner's sensitive-terms list under home (CF-13).
func TermsPath(home string) string { return filepath.Join(home, schema.Dir, schema.TermsFile) }

// LineRedactor reads the sensitive-terms list and builds the P2 line redactor
// (privguard.yaml P2 plus the owner's terms, D-124 ④). The list is read on
// every call, so an edit takes effect at once.
func LineRedactor(home string) (*privguard.LineRedactor, error) {
	terms, err := leaks.LoadTerms(TermsPath(home))
	if err != nil {
		return nil, err
	}
	var r *privguard.LineRedactor
	err = leaks.Safely(func() (failed error) {
		r, failed = privguard.NewLineRedactor(terms)
		return failed
	})
	return r, err
}

// RedactText replaces the lines of text that P2 or the terms list hit and
// returns how many. It fails when the terms list cannot be read: callers then
// send nothing rather than text that might hold a term.
func RedactText(home, text string) (string, int, error) {
	r, err := LineRedactor(home)
	if err != nil {
		return "", 0, err
	}
	out, n := r.Redact(text)
	return out, n, nil
}

// RedactSecrets replaces the lines of text that hold a secret (D-132): the
// check for text only the owner reads (digest, foreman status).
func RedactSecrets(text string) (string, int, error) {
	c, n, err := privguard.SecretsChecker{}.Check(text)
	if err != nil {
		return "", 0, err
	}
	return c.String(), n, nil
}

// RedactNotice is the one line `foreman status` ends with after a redaction.
func RedactNotice(n int) string {
	return fmt.Sprintf("注：%d 行含密钥类内容，已隐去\n", n)
}

// SetupDigest builds the daily digest sender (D-124 ③). It is nil when
// notification is off: there is nowhere to send it.
func (a *App) SetupDigest(cfg Config, n *notifywire.Channel) (*digest.Digester, error) {
	if n == nil {
		return nil, nil
	}
	loc := time.UTC
	if tz := cfg.Notify.Timezone; tz != "" {
		var err error
		if loc, err = time.LoadLocation(tz); err != nil {
			return nil, fmt.Errorf("notify timezone: %w", err)
		}
	}
	d := &digest.Digester{Work: a.Stores.Work, Global: a.Stores.Global, Clock: cfg.Clock, Loc: loc,
		Tracking: map[string]bool{}, Send: n.SendText, Quiet: n.Quiet, Logf: cfg.Logf,
		Redact: RedactSecrets}
	d.Projects = append(d.Projects, cfg.ProjectNames()...)
	for _, t := range a.Tracked {
		d.Projects = append(d.Projects, t.Name)
		d.Tracking[t.Name] = true
	}
	d.Quota = a.quotaWindows
	d.Docs = a.docsStatus
	d.Runs = func(ctx context.Context) (string, func(context.Context) error, error) { return a.records.Section(ctx) }
	d.Waste = turns.DigestFunc(a.Stores.Work, filepath.Join(cfg.Home, "runs-ok")) // D-166
	if l := a.live; l != nil {                                                    // D-331: the digest names live and unlived, the runner sends the alarms
		d.Live = l.Tracker
		l.Runner = &livetrack.Runner{Tracker: l.Tracker, Send: n.SendText, Alarm: l.Alarm, StuckAfter: l.Stuck, IdleAfter: l.Idle, OpenDaily: true, Stuck: d.Stuck}
	}
	return d, nil
}

// quotaWindows are the model quota windows of the status resources section.
func (a *App) quotaWindows(ctx context.Context) []digest.Quota {
	if a.Watch == nil {
		return nil
	}
	s, err := a.Watch.Snapshot(ctx)
	if err != nil && a.log != nil {
		a.log.Warn("digest: quota reading: " + err.Error())
	}
	out := make([]digest.Quota, 0, len(s.Models))
	for _, l := range s.Models {
		out = append(out, digest.Quota{Name: l.Resource, Remaining: l.Remaining, ResetsAt: l.ResetsAt})
	}
	return out
}

// foremanProject is the tracking-only project that is foreman's own
// repository (D-124 2).
const foremanProject = "foreman"

// docsStatus is digest.Digester.Docs (D-143): merges on the tracked branch
// since docs/dev/plan.md last changed, and the doc drift of its newest commit,
// both read from the mirror. Nil when foreman is not tracked or a read fails.
func (a *App) docsStatus(ctx context.Context) *digest.DocStatus {
	for _, t := range a.Tracked {
		if t.Name != foremanProject {
			continue
		}
		st, err := docsOf(ctx, t)
		if err != nil && a.log != nil {
			a.log.Warn("digest: docs: " + err.Error())
		}
		return st
	}
	return nil
}

func docsOf(ctx context.Context, t *Tracked) (*digest.DocStatus, error) {
	lag, err := t.Mirror.MergesSince(ctx, t.Branch, lint.PlanDoc)
	if err != nil {
		return nil, err
	}
	sha, err := t.Mirror.BranchSHA(ctx, t.Branch)
	if err != nil {
		return nil, err
	}
	files, err := t.Mirror.TreeFiles(ctx, sha)
	if err != nil {
		return nil, err
	}
	read := func(p string) (string, error) { return t.Mirror.Blob(ctx, sha, p) }
	return &digest.DocStatus{Lag: lag, Drift: lint.DocDrift(lint.Tree{Files: files, Read: read})}, nil
}

// tickDigest runs the digest check once per scheduler round. A failure is
// logged without record content and never stops the loop.
func (a *App) tickDigest(ctx context.Context, cfg Config) {
	a.SyncTracked(ctx, cfg.Clock, cfg.Logf)
	if err := a.reconcileLive(ctx, nil); err != nil && a.log != nil { // D-416: backfill what a missed deploy report left pending
		a.log.Warn("live: reconcile: " + err.Error())
	}
	if a.live != nil && a.live.Runner != nil {
		if err := a.live.Runner.Tick(ctx); err != nil && a.log != nil {
			a.log.Warn("live: " + err.Error())
		}
	}
	if a.Digest == nil {
		return
	}
	if sent, err := a.Digest.Tick(ctx); err != nil && a.log != nil {
		a.log.Warn("digest: " + err.Error())
	} else if sent && a.log != nil {
		a.log.Info("digest: sent")
	}
}

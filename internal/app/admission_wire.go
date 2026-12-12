package app

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// Admission standard wiring (D-323, D-324): the rectification requirement, the
// note for the development window and the reads of S3 and S6.

// wireRectify builds the rectification requirement submitter.
func (a *App) wireRectify(clk clock.Clock, logf func(string, ...any)) {
	a.rectify = &failure.Rectifications{DB: a.Stores.Global, Work: a.Stores.Work, Clock: clk, Logf: failure.LogfOr(logf),
		Sched: func() *sched.Scheduler { return a.Sched }}
}

// rectifyFn is the Rectify of project's onboarding target. Compose always runs
// wireRectify before any onboarding target is built, so a.rectify is set.
func (a *App) rectifyFn(project string) func(context.Context, []model.AdmissionFinding) {
	return func(ctx context.Context, fs []model.AdmissionFinding) {
		a.rectify.Report(ctx, project, fs)
	}
}

// notifyMain leaves text as a note for the development window (D-414): admission
// items that need configuration, credentials or repository settings are not the
// owner's to settle, so nothing goes to Telegram. Unlike a push it works before
// notification is wired, as Compose runs the first check.
func (a *App) notifyMain(clk clock.Clock) func(context.Context, string) {
	return func(ctx context.Context, text string) {
		_ = a.addMainNote(ctx, clk, text)
	}
}

// addMainNote stores text as a note from foreman, cut to the note limit.
func (a *App) addMainNote(ctx context.Context, clk clock.Clock, text string) error {
	if len(text) > note.MaxText {
		text = strings.ToValidUTF8(text[:note.MaxText], "")
	}
	_, err := note.Store{DB: a.Stores.Work, Clock: clk}.Add(ctx, "foreman", text)
	return err
}

// protectionFn reads the required status checks of the branch the project
// merges into; known is false when the token cannot read them or the branch has
// no protection. recover.ErrProtectionNA is returned when the repository's
// GitHub plan has no branch protection at all (D-327).
func (a *App) protectionFn(call ops.Call, repo ops.Repo, m *session.Mirror) func(context.Context) (bool, []string, error) {
	return func(ctx context.Context) (bool, []string, error) {
		branch, err := m.TargetBranch(ctx)
		if err != nil {
			return false, nil, err
		}
		p, err := a.Ops.BranchProtectionGet(ctx, call, repo, branch)
		if err == nil && p.PlanUnavailable {
			return false, nil, recover.ErrProtectionNA
		}
		if err == nil && p.Denied {
			// A fine-grained token is refused before GitHub looks at the plan
			// (D-328): on a private repository that is the same "no protection to
			// read" as the plan 403; public or unknown visibility keeps the warning.
			if private, perr := a.Ops.RepoPrivate(ctx, call, repo); perr == nil && private {
				return false, nil, recover.ErrProtectionNA
			}
		}
		if err != nil || !p.Available {
			return false, nil, err
		}
		return true, requiredContexts(p.Raw), nil
	}
}

// requiredContexts lists the required status check names of a branch
// protection document (both the contexts and the checks forms).
func requiredContexts(raw []byte) []string {
	var doc struct {
		RSC struct {
			Contexts []string `json:"contexts"`
			Checks   []struct {
				Context string `json:"context"`
			} `json:"checks"`
		} `json:"required_status_checks"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	out := doc.RSC.Contexts
	for _, c := range doc.RSC.Checks {
		out = append(out, c.Context)
	}
	return out
}

// tokenProbe is a read-only probe of the project's token: it lists open pull
// requests. A write probe would change the repository.
func (a *App) tokenProbe(call ops.Call, repo ops.Repo) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := a.Ops.PRListOpen(ctx, call, repo)
		return err
	}
}

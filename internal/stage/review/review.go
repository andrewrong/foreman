// Package review runs the review stage: a reviewer session, then, for an
// approved work step, the merge-back of the step's commits into the
// requirement branch (state-machine reconciler: running(review), reviewer
// result approve). It returns an event value; the caller calls
// state.Transition (MD-7).
package review

import (
	"context"
	"errors"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// Env is what the stage needs besides the request.
type Env struct {
	Session ctxmd.Env
	Integ   *integrate.Dir
	Mirror  *session.Mirror
}

// MergeBack asks for the squash merge-back of a work step after approval.
type MergeBack struct {
	ReqID, StepID string
	SessionRepo   string
	SessionBranch string         // foreman/<req id> in the session repo
	Subject       string         // squash commit subject; the Step-Id trailer is appended
	Identity      wsgit.Identity // identity of the refreshed session repo
}

// Request is one review Run.
type Request struct {
	Session   ctxmd.Request
	MergeBack *MergeBack // nil for integrate steps (S43)
}

// Run executes the reviewer session and maps its verdict to an event.
func Run(ctx context.Context, env Env, req Request) (model.Event, error) {
	res, err := env.Session.RunSession(ctx, req.Session)
	if err != nil {
		return model.Event{}, err
	}
	return Finish(ctx, env, req, res)
}

// Finish maps a finished reviewer session to an event and, for an approved
// work step, performs the merge-back.
func Finish(ctx context.Context, env Env, req Request, res ctxmd.Result) (model.Event, error) {
	if res.Parsed == nil {
		return res.Event, nil
	}
	if res.Parsed.ForemanDefect != nil {
		return ctxmd.ForemanDefectEvent(res), nil
	}
	ev := res.Event
	switch {
	case res.Parsed.Status == "spec_conflict":
		ev.Name, ev.Detail = model.EventSpecConflict, res.Parsed.Note
		return ev, nil
	case res.Parsed.Status == "access_request":
		return ctxmd.AccessRequestEvent(res), nil
	case res.Parsed.Status != "ok":
		return ctxmd.UnsupportedEvent(res), nil
	case res.Parsed.Verdict == "changes":
		ev.Name = model.EventReviewChanges
		if mb := req.MergeBack; mb != nil {
			// S52 records last_reviewed_sha=head: the head the reviewer saw.
			head, err := env.Integ.FetchFromSession(ctx, mb.SessionRepo, mb.SessionBranch, integrate.StepRefPrefix+"steps/"+mb.StepID)
			var he *integrate.HeadError
			switch {
			case errors.As(err, &he): // D-668: the verdict stands, the coder hears both
				ev.Head, ev.Findings = he.Tip, append(ev.Findings, headFinding(he))
			case err != nil:
				return model.Event{}, err
			default:
				ev.Head = head
			}
		}
		if res.Parsed.Findings != nil {
			for _, f := range *res.Parsed.Findings {
				mf := model.Finding{Severity: f.Severity, Problem: f.Problem, CloseWhen: f.CloseWhen}
				if f.Location != nil {
					mf.Path, mf.Line = f.Location.Path, f.Location.Line
				}
				ev.Findings = append(ev.Findings, mf)
			}
		}
		return ev, nil
	}
	if req.MergeBack == nil {
		ev.Name = model.EventReviewApprove
		return ev, nil
	}
	merged, err := mergeBack(ctx, env, *req.MergeBack)
	if err != nil {
		var ce *integrate.ConflictError
		if errors.As(err, &ce) {
			return conflictEvent(ctx, env, *req.MergeBack, ev, ce)
		}
		var he *integrate.HeadError
		if errors.As(err, &he) { // D-668: nothing was merged; back to the coder
			ev.Name, ev.Head, ev.Findings = model.EventReviewChanges, he.Tip, []model.Finding{headFinding(he)}
			return ev, nil
		}
		return model.Event{}, err
	}
	ev.Name, ev.Head = model.EventReviewApprove, merged
	return ev, nil
}

// MergeOnly is the merge-back of a fix step whose check passed and that gets no
// review of its own because the integrate review follows (S41f, D-162). It
// returns the check_pass event with the merge-back commit in Merged, or
// merge_back_conflict for a real content conflict (S54c).
func MergeOnly(ctx context.Context, env Env, m MergeBack, pass model.Event) (model.Event, error) {
	merged, err := mergeBack(ctx, env, m)
	if err != nil {
		var ce *integrate.ConflictError
		if errors.As(err, &ce) {
			return conflictEvent(ctx, env, m, model.Event{Usage: pass.Usage}, ce)
		}
		var he *integrate.HeadError
		if errors.As(err, &he) {
			fail := ctxmd.HeadFail(he.Tip, he.Error())
			fail.Usage = pass.Usage
			return fail, nil
		}
		return model.Event{}, err
	}
	pass.Merged = merged
	return pass, nil
}

// mergeBack refreshes the mirror view (Mirror.Update, then SyncFromMirror,
// in that order), fetches the step's head from the session repo with the
// hardened fetch and squashes it onto the requirement branch. SquashMergeBack
// is idempotent on the Step-Id trailer, so a repeat after a crash is a no-op.
func mergeBack(ctx context.Context, env Env, m MergeBack) (string, error) {
	if err := env.Mirror.Update(ctx); err != nil {
		return "", err
	}
	if err := env.Integ.SyncFromMirror(ctx); err != nil {
		return "", err
	}
	ref := integrate.StepRefPrefix + "steps/" + m.StepID
	if _, err := env.Integ.FetchFromSession(ctx, m.SessionRepo, m.SessionBranch, ref); err != nil {
		return "", err
	}
	res, err := env.Integ.SquashMergeBack(ctx, integrate.MergeSpec{ReqID: m.ReqID, StepID: m.StepID, StepRef: ref, Subject: m.Subject})
	if err != nil {
		return "", err
	}
	// The next step's session must start from the requirement branch as it is
	// now. Refresh is repeatable, so it also runs for AlreadyMerged after a crash.
	if err := env.Mirror.ImportBranch(ctx, env.Integ.Path, m.SessionBranch); err != nil {
		return "", err
	}
	if _, err := env.Mirror.Refresh(ctx, m.SessionRepo,
		session.Spec{ReqID: m.ReqID, BaseBranch: m.SessionBranch, DefaultBranch: env.Integ.Default, Identity: m.Identity}); err != nil {
		return "", err
	}
	return res.SHA, nil
}

func headFinding(he *integrate.HeadError) model.Finding {
	return model.Finding{Severity: "blocking", Path: "-", Problem: he.Error(), CloseWhen: "the requirement branch holds the session's final commit"}
}

// conflictLead is the first line foreman writes into the "previous failure"
// section of the coder's next context.md (the failing "test" name).
const conflictLead = "merge-back conflict"

// conflictEvent is merge_back_conflict for a step whose changes truly
// conflict with the requirement branch (D-150). The squash was already
// rebased onto the branch by the program, so what is left is a content
// conflict only the coder can resolve. The coder's session repo has no
// remote, so the target is first put into it as integrate.BaseRef, and the
// event carries the files and the instruction to rebase onto that ref.
func conflictEvent(ctx context.Context, env Env, m MergeBack, ev model.Event, ce *integrate.ConflictError) (model.Event, error) {
	if _, err := env.Integ.SessionBase(ctx, m.SessionRepo, m.ReqID); err != nil {
		return model.Event{}, err
	}
	files, shown := strings.Join(ce.Files, ", "), strings.Join(ce.Files, ", ")
	if len(ce.Files) == 0 { // D-741: ambiguous histories with equal trees
		files = "none: no file differs; the session rewrote commits that are already on the requirement branch"
		shown = "（没有内容不同的文件可列：会话改写了需求分支上已有的提交，两边历史对不上）"
	}
	ev.Name, ev.Detail = model.EventMergeBackConfl, "real content conflict in: "+shown
	ev.FailingTests, ev.Conflict = []string{conflictLead}, true
	ev.LogTail = "Real content conflict: this step's changes do not apply onto the requirement branch, " +
		"which moved on after your session branch was cut (other requirements changed the same files).\n" +
		"Conflicting files: " + files + "\n" +
		"The current target is in your repository as the ref " + integrate.BaseRef + ". There is no remote and you cannot fetch.\n" +
		"Run: git rebase " + integrate.BaseRef + "\n" +
		"Resolve the conflicts in the files above so that both sides' intent is kept, finish the rebase, and make sure the checks still pass."
	return ev, nil
}

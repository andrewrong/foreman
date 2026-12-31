package check

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/privguard"
)

// privacy is the check-stage scan of D-131 1: the step's commits since the
// squash base go through the same gate as a push. A finding is check_fail (the
// coder fixes it before merge-back); a scan that cannot run is an error. What
// only an allow mark covers goes to the machine as one question (D-709): it
// gives the coder one round, then asks the owner.
func privacy(ctx context.Context, env Env, r Request, head string) (model.Event, bool, error) {
	reqID := strings.TrimPrefix(r.SessionBranch, "foreman/")
	base, err := env.Integ.StepBase(ctx, reqID, integrate.StepRefPrefix+"steps/"+r.StepID)
	if err != nil {
		return model.Event{}, false, fmt.Errorf("check: privacy scan base: %w", err)
	}
	env.Proof.DefaultRef = "refs/remotes/mirror/" + env.Integ.Default
	err = env.Proof.Scan(ctx, env.Gate, reqID, r.StepID, env.Integ.Path, base, head)
	var refused *privguard.Refusal
	var marked *integrate.MarkedRefusal
	switch {
	case err == nil:
		return model.Event{}, false, nil
	case !errors.As(err, &refused):
		return model.Event{}, false, fmt.Errorf("check: privacy scan: %w", err)
	}
	advice, signature := "", ""
	report := func(name string) model.Event {
		return model.Event{Name: name, Head: head, Detail: signature, FailingTests: []string{"privguard"},
			LogTail: refused.Report("step") + advice + rewriteAdvice(base)}
	}
	if errors.As(err, &marked) {
		advice = markAdvice
		asked, offered, err := env.Proof.Marks.Settle(ctx, env.Proof.Project, reqID, marked)
		if err != nil {
			return model.Event{}, false, fmt.Errorf("check: privacy marks: %w", err)
		}
		if asked != "" {
			ev := report(model.EventMarkAsk)
			ev.Detail = model.MarkAskPrefix + asked
			if !offered {
				ev.Detail = model.MarkTooManyPrefix + asked
			}
			return ev, true, nil
		}
		// A new mark beside other findings is not the last failure again.
		signature = "新加的放行标记：\n" + strings.Join(marked.Places(), "\n")
	}
	return report(model.EventCheckFail), true, nil
}

const markAdvice = "\nA new gitleaks:allow or privguard:allow mark does not count: only the owner can let a marked line through, and never a private key, a curl credential, a Kubernetes secret or anything else found over several lines. Do not mark a fake secret or address: build it at run time (assemble or generate it in the test), so that no scanner finds it in any file or commit."

// rewriteAdvice tells the coder how to get a finding out of the step: the
// scan reads every commit, so a later commit that removes the line does not. It
// closes the report, because a cut failure text keeps its end.
func rewriteAdvice(base string) string {
	return "\nThe privacy gate (privguard and gitleaks) refused this step. Rewrite your own unmerged commits of it: git reset --soft " + base +
		", fix the files or the message, commit again with a plain git commit (no --author, -C or -c, so it takes the configured identity). Do not add a commit that removes the line, and do not push."
}

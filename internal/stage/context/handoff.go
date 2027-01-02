package context

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// MaxHandoffBytes caps the stat inside a handoff note.
const MaxHandoffBytes = 4 << 10

// Handoff marks a coder session that starts a repair round in a new session
// (D-301). Kind is the event that opened the round; the note is assembled from
// facts only, never summarised by a model.
type Handoff struct {
	Kind  string // check_fail | review_changes | ci_fail | merge_conflict | merge_back_conflict
	Round int
	Stat  string // git diffstat of the branch against the base
	Range string
}

func handoffReason(kind string) string {
	switch kind {
	case "check_fail":
		return "the checks failed on the branch"
	case "review_changes":
		return "the reviewer requested changes"
	case "ci_fail":
		return "CI failed on the pull request"
	case "merge_conflict":
		return "the pull request conflicts with the default branch"
	case "merge_back_conflict":
		return "the branch conflicts with the default branch"
	}
	return kind
}

// handoffNote renders the note of a fresh repair session: why it starts, what
// the branch changed, the original requirement and what the last round tried.
func handoffNote(in Input) []string {
	h := in.Handoff
	reason := handoffReason(h.Kind)
	out := []string{
		fmt.Sprintf("This is repair round %d in a new session: the earlier session is not resumed, so everything you need is below. Commits on the branch are kept.", h.Round),
		"", "### Why this round started", "", "Because " + reason + ".",
	}
	if f := in.LastFailure; f != nil && len(f.FailingTests) > 0 {
		out = append(out, "Failing: "+strings.Join(f.FailingTests, ", ")+" (log in Previous failure).")
	}
	for _, f := range in.OpenFindings {
		out = append(out, fmt.Sprintf("- %s [%s] %s: %s", f.ID, f.Severity, f.Location, f.Problem))
	}
	out = append(out, "", "### Branch change against the base", "")
	if h.Range != "" {
		out = append(out, "Range: "+h.Range)
	}
	stat := strings.TrimSpace(h.Stat)
	if len(stat) > MaxHandoffBytes {
		stat = stat[:MaxHandoffBytes]
	}
	if stat == "" {
		stat = "(no change recorded)"
	}
	out = append(out, "```", stat, "```", "", "### Original requirement", "", "Goal: "+in.Goal)
	for _, a := range in.Outcome {
		out = append(out, fmt.Sprintf("- %s: %s", a.ID, a.EARS))
	}
	out = append(out, "Step "+in.StepID+": "+in.StepGoal)
	for _, a := range in.StepAcceptance {
		out = append(out, fmt.Sprintf("- %s: %s", a.ID, a.EARS))
	}
	out = append(out, "", "### What the previous round tried", "")
	if len(in.Attempts) == 0 {
		out = append(out, "(no earlier run recorded)")
	}
	for _, a := range in.Attempts {
		out = append(out, fmt.Sprintf("- outcome %s: %s", a.Outcome, clipRunes(strings.TrimSpace(a.Note), 500)))
	}
	return out
}

// DivergedHandoff is the hand-off of a remote requirement branch that no longer
// holds foreman's commits (D-151, D-741).
func DivergedHandoff(reqID string, err error) error {
	return model.NeedsAction("需求分支在 foreman 之外被改动：远端分支与 foreman 本地的提交已分叉。foreman 不会强制推送；"+
		"请查看远端 foreman/"+reqID+" 分支上多出的提交，处理好（合并或删除该分支）之后用 foreman resume 继续", err)
}

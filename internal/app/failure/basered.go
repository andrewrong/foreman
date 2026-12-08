package failure

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// BaseRedDraft is the bug requirement made for a red base sha (RES-BASE, D-067):
// P0, the failing workflows and jobs in the goal, and the bounded log excerpt in
// bug.observed, where the coder reads it. Acceptance is the failing CI jobs going
// green (verify ci, D-296); when the jobs could not be listed, the workflows.
func BaseRedDraft(sha string, workflows, jobs []string, logTail string) model.Draft {
	short := sha
	if len(short) > 8 {
		short = short[:8]
	}
	what := workflows
	if len(what) == 0 {
		what = []string{"ci"}
	}
	title := "Fix red base " + short + ": " + strings.Join(what, ", ")
	if r := []rune(title); len(r) > 80 {
		title = string(r[:79]) + "…"
	}
	failing := what
	if len(jobs) > 0 {
		failing = jobs
	}
	detail := ciNames(failing) + ": the base branch head is green again"
	observed := fmt.Sprintf("Workflow runs failed on base commit %s: %s. Failing jobs: %s.", sha, strings.Join(what, ", "), strings.Join(failing, ", "))
	if logTail != "" {
		observed += "\nLog excerpt:\n" + logTail
	}
	return model.Draft{SchemaVersion: 1, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100, Priority: string(model.P0),
		Spec: model.Spec{
			Title:  title,
			Goal:   fitList("The default branch is red at "+short+". Failing workflows: "+strings.Join(what, ", ")+". Failing jobs: ", failing, ". Make them pass without weakening them; see bug.observed for the log.", 500),
			Change: []string{"."},
			Bug: &model.BugInfo{Observed: observed, Expected: "Every workflow run on the base branch head concludes success.",
				Repro: []string{"Open the failing runs of commit " + sha + " on the default branch"}, CauseStatus: model.CauseSuspected},
			Outcome: []model.Acceptance{{ID: "A1", EARS: fmt.Sprintf("系统应当使主干上失败的工作流（%s）通过", strings.Join(what, "、")),
				Verify: model.VerifyCI, VerifyDetail: detail}},
		},
		SingleStep: &model.SingleStep{Goal: fitList("Fix the failing CI jobs: ", failing, ".", 300), Acceptance: []string{"A1"}, Touches: []string{"."}}}
}

// ciNames joins job names as a verify=ci detail head (`job[, job]`): a comma or
// colon inside a name would split it, so they are replaced.
func ciNames(names []string) string {
	clean := make([]string, 0, len(names))
	for _, n := range names {
		clean = append(clean, strings.NewReplacer(",", " ", ":", " ").Replace(n))
	}
	return strings.Join(clean, ", ")
}

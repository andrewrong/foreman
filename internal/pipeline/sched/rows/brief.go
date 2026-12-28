package rows

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// The briefs a session is told and the diff and review packet selectors the
// scheduler gathers them with; plain data, aliased in package sched.

// DiffSpec selects the diff a reviewer reads. Base empty means the default
// branch of the mirror; Branch set means the requirement branch (the
// integrate step reviews the pull request) instead of the step's own ref.
type DiffSpec struct {
	StepID, Branch, Base string
	Items                []string // the acceptance items of the step, to find those with no new covers test (D-294)
}

// ReviewPacket is what the program reads from the repository for a reviewer
// (D-155, D-162): the stat and the diff with 3 lines of context. When
// Truncated, Omitted lists the files the diff leaves out; DiffBytes is the
// size of the whole diff.
type ReviewPacket struct {
	Stat, Diff string
	Truncated  bool
	Omitted    []OmittedFile
	DiffBytes  int
	Range      string   // base...head the diff was taken between
	Uncovered  []string // DiffSpec.Items no covers test of the history names (D-294)
	Guarded    []string // changed files a guardrail glob matches (D-555)
}

// OmittedFile is a changed file left out of a cut diff; Added and Deleted are
// its changed lines (-1 for a binary file).
type OmittedFile struct {
	Path           string
	Added, Deleted int
}

// Acc is one acceptance item of a Brief.
type Acc struct{ ID, EARS string }

// StepAcc is an acceptance item of the current step with how it is verified.
type StepAcc struct{ ID, EARS, Verify, VerifyDetail string }

// StepLine is one line about another step of the requirement.
type StepLine struct{ ID, Type, Goal, State string }

// Failure is the open kind=check finding of the previous attempt (ACR-01).
type Failure struct {
	FailingTests []string
	LogTail      string
	Repeats      []string // privguard refusals restated because the requirement was refused for them before (D-160)
}

// FindingLine is one open finding.
type FindingLine struct{ ID, Severity, Location, Problem, CloseWhen string }

// Attempt is an earlier coder Run of a step: how it ended and what it wrote.
type Attempt struct{ Outcome, Note string }

// Prereq is a merged `after` prerequisite of the requirement and the commit it
// merged as on the default branch (empty when unknown), D-512.
type Prereq struct{ ID, SHA string }

// Handoff is the mechanical facts of a repair round that starts a new coder
// session (D-301): the event that opened it, the round number and the branch
// diffstat against the base.
type Handoff struct {
	Kind        string
	Round       int
	Stat, Range string
}

// BugInfo is spec.bug of a bug requirement as the coder is told it (D-358):
// the observed failure with its log excerpt, the expected behaviour, the repro.
type BugInfo struct {
	Observed, Expected string
	Repro              []string
	Cause              string
}

// InputSample is one real sample of external input of the requirement (D-522).
type InputSample struct {
	Name, Kind, Source, CapturedAt string
	Sample, Unavailable            string
	// Proven says the project's fake judge passes Sample (D-666).
	Proven bool
}

// InputSamples is the brief's view of the stored inputs. A sample is Proven
// only when check passes it: stored before D-666, or with no check, it is not.
func InputSamples(in []model.Input, check func(field string, in model.Input) []string) []InputSample {
	var out []InputSample
	for n, i := range in {
		proven := i.Sample != "" && check != nil && len(check(fmt.Sprintf("inputs[%d].sample", n), i)) == 0
		out = append(out, InputSample{Name: i.Name, Kind: i.Kind, Source: i.Source, CapturedAt: i.CapturedAt, Sample: i.Sample, Unavailable: i.SampleUnavailable, Proven: proven})
	}
	return out
}

// Brief is what a session is told, gathered from the database (protocol-run
// PF-CTX); the stage renders it.
type Brief struct {
	Role, Constitution, Goal string
	ReqKind                  string // "bug" or "feature": picks the skills of the session (D-245)
	Outcome                  []Acc
	Boundaries               []string
	Change                   []string // spec.change of the whole requirement (D-182)
	Bug                      *BugInfo // spec.bug of a bug requirement; coder only (D-358)
	StepID, StepGoal         string
	StepAcceptance           []StepAcc
	Others                   []StepLine
	LastFailure              *Failure
	Attempts                 []Attempt // coder only: earlier coder Runs of the step, newest first (D-111)
	OpenFindings             []FindingLine
	Diff                     string // reviewers only
	// Reviewers only (D-155, D-162): the rest of the review packet. Checks says
	// what the checks already proved and how each acceptance item is verified.
	Stat, Checks string
	Truncated    bool
	Omitted      []OmittedFile
	DiffBytes    int
	Range        string
	Uncovered    []string // reviewers only: acceptance items with no new covers test (D-294)
	Guarded      []string // reviewers only: changed files on the guardrail list; the owner approves them at merge (D-555)
	// RedGreenWarning are the lines of the latest check Run's note that say the
	// red-green proof failed, and why the coder says it could not (D-300); reviewers only.
	RedGreenWarning []string
	Prereqs         []Prereq // coder only: merged `after` prerequisites, already in the branch (D-512)
	Guidance        string   // the guidance injected into the step (inject_guidance); coder and reviewer (D-594)
	Hint            string   // both roles: the previous Run of the step went silent and was ended (D-141 2)
	Handoff         *Handoff // coder only: set on the first session of a repair round (D-301)
	// Inputs and Assumptions are the draft's real samples and unverified
	// assumptions (D-522); both roles.
	Inputs      []InputSample
	Assumptions []string
	// Design are the requirement's attached design files (D-524); both roles.
	Design []DesignFile
}

// DesignFile is one attached design file of requirement Req: its stored name
// and the draft's note about it.
type DesignFile struct {
	Req, Name, Note string
}

// ChecksText says what the program already proved (a review runs only after
// the check stage passed on this head) and how each acceptance item of the
// step is verified.
func ChecksText(req Req, st Step) string {
	var b strings.Builder
	b.WriteString("Lint, build and tests (L0) passed on this head before this review; do not run them again.\n")
	for _, a := range req.Spec.Outcome {
		for _, id := range st.Acceptance {
			if a.ID == id {
				fmt.Fprintf(&b, "- %s verify: %s %s\n", a.ID, a.Verify, a.VerifyDetail)
			}
		}
	}
	if exec := ExecutableAcceptance(req.Spec.Outcome, st.Acceptance); len(exec) > 0 { // D-238
		ids := make([]string, len(exec))
		for i, a := range exec {
			ids[i] = a.ID
		}
		fmt.Fprintf(&b, "Acceptance items %s (verify command) were executed by the check stage on this head and passed; do not run or re-judge them. Only verify=reading items are yours.\n", strings.Join(ids, ", "))
	}
	if ci := CIItems(req.Spec.Outcome, st.Acceptance); len(ci) > 0 { // D-296
		ids := make([]string, len(ci))
		for i, c := range ci {
			ids[i] = c.ID
		}
		fmt.Fprintf(&b, "Acceptance items %s (verify ci) are verified by the CI jobs %s on the pull request head, not executed locally; do not re-judge them.\n", strings.Join(ids, ", "), strings.Join(CIJobs(ci), ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

// CIItem is a verify=ci acceptance item with the CI jobs that prove it (D-296).
type CIItem struct {
	ID   string
	Jobs []string
}

// CIItems picks, of the given acceptance ids, the verify=ci items of the outcome.
func CIItems(outcome []model.Acceptance, ids []string) []CIItem {
	var out []CIItem
	for _, a := range outcome {
		if a.Verify == model.VerifyCI && slices.Contains(ids, a.ID) {
			out = append(out, CIItem{ID: a.ID, Jobs: model.CIJobs(a.VerifyDetail)})
		}
	}
	return out
}

// CIJobs are the distinct job names of the items, in order.
func CIJobs(items []CIItem) []string {
	var out []string
	for _, it := range items {
		for _, j := range it.Jobs {
			if !slices.Contains(out, j) {
				out = append(out, j)
			}
		}
	}
	return out
}

// ExecutableAcceptance picks, of the step's acceptance ids, the items with
// verify=command (D-238). A verify=test detail describes the behaviour, not a
// command, and its tests run in L0; reading items stay with the reviewer. Ids
// not in the outcome (fix-step findings) are skipped.
func ExecutableAcceptance(outcome []model.Acceptance, ids []string) []AccCmd {
	var out []AccCmd
	for _, id := range ids {
		for _, a := range outcome {
			if a.ID == id && a.Verify == model.VerifyCommand && strings.TrimSpace(a.VerifyDetail) != "" {
				out = append(out, AccCmd{ID: id, Command: a.VerifyDetail})
			}
		}
	}
	return out
}

// The token keys of runs.usage; the scheduler's budget guard sums them in SQL,
// so writer and reader cannot drift apart.
const (
	UsageKeyInput  = "input_tokens"
	UsageKeyOutput = "output_tokens"
)

// UsageJSON is the runs.usage column: NULL when the model reported nothing
// (unknown is not zero, D-091), otherwise the keys of entities.yaml E-RUN plus
// the turns and cost of the stream's result event. A reviewer's Run also
// records the size of the diff it was given and whether it was cut (D-162), so
// cost can be compared with diff size.
func UsageJSON(u model.Usage) (any, error) {
	if !u.Known {
		return nil, nil
	}
	m := map[string]any{UsageKeyInput: u.Input, UsageKeyOutput: u.Output,
		"cache_read_tokens": u.CacheRead, "cache_creation_tokens": u.CacheWrite, "turns": u.Turns, "cost_usd": u.CostUSD}
	if u.DiffBytes > 0 {
		m["diff_bytes"], m["diff_truncated"] = u.DiffBytes, u.DiffCut
	}
	if u.Models != "" {
		m["models"] = strings.Split(u.Models, ",")
	}
	raw, err := json.Marshal(m)
	return string(raw), err
}

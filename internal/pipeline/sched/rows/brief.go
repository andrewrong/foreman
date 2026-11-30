package rows

import (
	"fmt"
	"strings"
)

// The briefs a session is told and the diff and review packet selectors the
// scheduler gathers them with; plain data, aliased in package sched.

// DiffSpec selects the diff a reviewer reads. Base empty means the default
// branch of the mirror; Branch set means the requirement branch (the
// integrate step reviews the pull request) instead of the step's own ref.
type DiffSpec struct {
	StepID, Branch, Base string
}

// ReviewPacket is what the program reads from the repository for a reviewer
// (D-155): the stat, the diff with as much context as fits, and where the
// changed symbols are used.
type ReviewPacket struct{ Stat, Diff, Mode, Refs string }

// Acc is one acceptance item of a Brief.
type Acc struct{ ID, EARS string }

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

// Brief is what a session is told, gathered from the database (protocol-run
// PF-CTX); the stage renders it.
type Brief struct {
	Role, Constitution, Goal string
	Outcome                  []Acc
	Boundaries               []string
	StepID, StepGoal         string
	StepAcceptance           []Acc
	Others                   []StepLine
	LastFailure              *Failure
	Attempts                 []Attempt // coder only: earlier coder Runs of the step, newest first (D-111)
	OpenFindings             []FindingLine
	Diff                     string // reviewers only
	// Reviewers only (D-155): the rest of the review packet. Checks says what
	// the checks already proved and how each acceptance item is verified.
	Stat, DiffMode, Refs, Checks string
	Guidance                     string // coder only: the rescuer guidance injected into the step (inject_guidance)
	Hint                         string // both roles: the previous Run of the step went silent and was ended (D-141 2)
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
	return strings.TrimRight(b.String(), "\n")
}

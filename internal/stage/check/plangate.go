package check

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// PlanRequest is one run of the test plan gate (D-247).
type PlanRequest struct {
	RunID, StepID string
	SessionRepo   string
	SessionBranch string // foreman/<req id> in the session repo
	RunDir        string
	// Acceptance are the requirement's executable items; each one's command must
	// fail on the author's head.
	Acceptance []AcceptanceItem
	// Commands, FullOn, Profiles and Override are the project's L0, as in Request.
	// They are the red check of a requirement whose acceptance has no command.
	Commands [][]string
	FullOn   []string
	Profiles []model.Profile
	Override map[string]model.ProfileOverride
}

// PlanGate is the program's verdict on the author's work (D-247): the head is
// fetched like a check's, only test files may differ from the default branch,
// and every acceptance command must fail for the right reason (a named failing
// test, or code that does not compile because the behaviour is missing). A
// verdict that rejects carries the reason and the command's output as it is,
// for the same author session to read.
func PlanGate(ctx context.Context, env Env, r PlanRequest) (model.Event, error) {
	ref := integrate.StepRefPrefix + "steps/" + r.StepID
	head, err := env.Integ.FetchFromSession(ctx, r.SessionRepo, r.SessionBranch, ref)
	if err != nil {
		return model.Event{}, fmt.Errorf("plan gate: fetch session head: %w", err)
	}
	cr := Request{StepID: r.StepID, SessionBranch: r.SessionBranch}
	if ev, bad, err := forbidden(ctx, env, head); err != nil || bad {
		return ev, err
	}
	if ev, bad, err := privacy(ctx, env, cr, head); err != nil || bad {
		return ev, err
	}
	files, err := env.Integ.PRFiles(ctx, head)
	if err != nil {
		return model.Event{}, fmt.Errorf("plan gate: list changed files: %w", err)
	}
	if ev, bad := onlyTests(head, files); bad {
		return ev, nil
	}
	base, err := env.Integ.MergeBase(ctx, head)
	if err != nil {
		return model.Event{}, fmt.Errorf("plan gate: base of the head: %w", err)
	}
	type probe struct {
		label, name string
		job         l0Job
	}
	var probes []probe
	for _, it := range r.Acceptance {
		if strings.TrimSpace(it.Command) != "" {
			probes = append(probes, probe{"acceptance " + it.ID + " (" + it.Command + ")", it.ID, l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: head, Base: base,
				Commands: [][]string{{"sh", "-c", acceptanceWrap, "acceptance", it.Command}}}})
		}
	}
	if len(probes) == 0 { // verify=test items describe behaviour: the project's L0 must fail on them
		probes = append(probes, probe{"the project's L0", "L0", l0Job{RunID: r.RunID, RunDir: r.RunDir, Head: head, Base: base,
			Commands: r.Commands, FullOn: r.FullOn, Profiles: r.Profiles, Override: r.Override}})
	}
	var note []string
	for _, p := range probes {
		ev, err := runL0(ctx, env, p.job)
		if err != nil {
			return ev, err
		}
		switch ev.Name {
		case model.EventCheckPass:
			return rejectPlan(head, fmt.Sprintf("%s already passes on the test-only head: the tests prove nothing until they fail", p.label), runLog(r.RunDir)), nil
		case model.EventCheckFail:
			if !redForRightReason(ev) {
				return rejectPlan(head, fmt.Sprintf("%s fails, but not for the right reason: it must fail on a named test assertion or on a symbol the production code does not have yet", p.label), ev.LogTail), nil
			}
			note = append(note, p.name+" red")
		default:
			return ev, nil // infra: the environment, not the plan
		}
	}
	return model.Event{Name: model.EventCheckPass, Head: head, Note: "plan red: " + strings.Join(note, "; ")}, nil
}

func rejectPlan(head, detail, log string) model.Event {
	return model.Event{Name: model.EventCheckFail, Head: head, Detail: detail, LogTail: logTail(detail + "\n" + log)}
}

// onlyTests rejects a head that changes anything but test files (or nothing).
func onlyTests(head string, files []string) (model.Event, bool) {
	var other []string
	for _, f := range files {
		if !IsTestFile(f) {
			other = append(other, f)
		}
	}
	switch {
	case len(files) == 0:
		return rejectPlan(head, "the head has no commit: commit the test files you wrote", ""), true
	case len(other) > 0:
		return rejectPlan(head, "you may change only test files in this stage; these are not test files: "+strings.Join(other, ", ")+". Revert them: the coder writes production code.", ""), true
	}
	return model.Event{}, false
}

// redForRightReason: a named failing test, the compiler's words for code that
// does not exist yet, or what pytest prints for either (D-285).
func redForRightReason(ev model.Event) bool {
	if len(ev.FailingTests) > 0 {
		return true
	}
	for _, m := range []string{"undefined:", "has no field or method"} {
		if strings.Contains(ev.LogTail, m) {
			return true
		}
	}
	return pytestRed(ev.LogTail)
}

func runLog(runDir string) string {
	b, err := os.ReadFile(filepath.Join(runDir, L0LogFile))
	if err != nil {
		return ""
	}
	return string(b)
}

// IsTestFile says whether a repository path is a test file by the common
// conventions of the languages foreman manages: the name or the directory.
func IsTestFile(p string) bool {
	dir, name := path.Split(p)
	for _, d := range strings.Split(strings.Trim(dir, "/"), "/") {
		switch d {
		case "test", "tests", "__tests__", "testdata":
			return true
		}
	}
	stem := strings.TrimSuffix(name, path.Ext(name))
	return strings.HasPrefix(name, "test_") || strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, "_spec") ||
		strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
}

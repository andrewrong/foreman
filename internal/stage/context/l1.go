package context

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/privguard"
)

// L1State is what one reading of the L1 check runs of a head means.
type L1State int

const (
	L1Pending L1State = iota // not finished; Event is set only at the deadline
	L1Pass
	L1Fail  // a real failure: Event is l1_fail
	L1Rerun // a transient failure; the failed jobs were rerun, no event (ACR-10)
)

// L1Request is one reading. Checks are the check runs of Head (OP-07).
type L1Request struct {
	Head   string
	PR     int
	Call   ops.Call
	Checks []ops.CheckRun
	// Runs are the workflow runs of Head (OP-08); ReadL1 reads them itself.
	Runs []ops.Run
	// BaseRun is the latest push run of the default branch (OP-08), nil if none.
	BaseRun *ops.Run
	// Reruns is how often L1 was already rerun for Head (E-PR.l1_reruns).
	Reruns int
	// MarkRerun records the rerun for Head before the rerun is requested, so a
	// crash in between cannot lead to a second rerun (at most one per head).
	MarkRerun func(ctx context.Context, head string) error
	// ReworkedAt is when the requirement's latest check run started: a failed run
	// that ended before it was already handled by a repair round (D-646).
	// RerunAt is when the rerun for Head was requested, Now the time of this
	// reading. Zero values switch the D-646 judgements off.
	ReworkedAt, RerunAt, Now time.Time
	// QuotaRerunAt is when the jobs were last rerun because the Actions quota
	// was used up (D-684).
	QuotaRerunAt time.Time
	// CIJobs are the CI jobs the requirement's verify=ci acceptance items name
	// (D-296): after every check passed, each must have concluded success on Head.
	CIJobs []string
	// DeadlinePassed: only then does a pending L1 become an event (S38, S48).
	DeadlinePassed bool
}

// L1Result is the outcome of ReadL1.
type L1Result struct {
	State L1State
	Event *model.Event
}

// ReadL1 judges the check runs of Head. A failure is classified before it is
// reported (state-machine reconciler, ACR-10): a cancelled job, a kill
// (exit 137), a job without a failing test, or the same job failing on the
// default branch is rerun once per head with OP-09 and gives no event; only a
// failure that survives the rerun, or is not transient, is l1_fail.
//
// D-100 ④: L1 is every check that was actually triggered on the head. The
// workflow runs of the head are read next to its check runs: a workflow that
// was triggered but has not created its jobs yet is waited for, while a
// workflow its path filter kept from starting has no run at all and is not.
// Any failure, whatever the workflow, fails L1; GitHub's required checks are
// not consulted.
func ReadL1(ctx context.Context, env L1Env, r L1Request) (L1Result, error) {
	runs, err := env.Ops.RunsList(ctx, r.Call, env.Repo, ops.RunsFilter{HeadSHA: r.Head, PerPage: 30})
	if err != nil {
		return L1Result{}, err
	}
	r.Checks, r.Runs = Current(r.Checks, runs) // only the latest attempt of each workflow counts
	runs = r.Runs
	switch Verdict(r.Checks, runs) {
	case "pass":
		if missing := unprovenJobs(r.Checks, runs, r.CIJobs); len(missing) > 0 {
			return L1Result{State: L1Fail, Event: &model.Event{Name: model.EventL1Fail, Head: r.Head, PR: r.PR, FailingTests: missing, FailedChecks: missing,
				LogTail: "L1 passed, but the CI job(s) that verify=ci acceptance items name, or that run a whole suite foreman left to CI (D-732), did not conclude success on this head: " + strings.Join(missing, ", ") +
					" (the job did not run, was skipped, or is named differently); it is not proven; " + seenNames(r.Checks, runs), CI: ciTiming(runs)}}, nil
		}
		return L1Result{State: L1Pass, Event: &model.Event{Name: model.EventL1Pass, Head: r.Head, PR: r.PR, CI: ciTiming(runs)}}, nil
	case "fail":
		return readFailure(ctx, env, r)
	case "action_required":
		return L1Result{}, model.NeedsAction("CI 的工作流需要人工批准才能运行（GitHub 上显示 action required，常见于外部贡献或受保护的环境）；请在 GitHub 的 Actions 页面批准该运行，之后 foreman 会继续等待 CI",
			errors.New("l1: a workflow run needs approval in GitHub (action_required)"))
	}
	return L1Result{State: L1Pending, Event: pendingEvent(r)}, nil
}

// unprovenJobs are the named CI jobs with no proof on the head (D-296, D-435).
// A name is proven by a successful check run of that name (a matrix job
// "name (args)" counts as "name") or by a successful run of the workflow of
// that name (the workflow's `name:`, as GitHub reports it for the run).
func unprovenJobs(checks []ops.CheckRun, runs []ops.Run, jobs []string) []string {
	var out []string
	for _, j := range jobs {
		ok := slices.ContainsFunc(checks, func(c ops.CheckRun) bool {
			return (c.Name == j || strings.HasPrefix(c.Name, j+" (")) && c.Status == "completed" && c.Conclusion == "success"
		}) || slices.ContainsFunc(runs, func(w ops.Run) bool {
			return w.Name == j && w.Status == "completed" && w.Conclusion == "success"
		})
		if !ok && !slices.Contains(out, j) {
			out = append(out, j)
		}
	}
	return out
}

// seenNames lists the check run and workflow run names on the head with their
// conclusions, so a wrongly named CI job is self-explanatory.
func seenNames(checks []ops.CheckRun, runs []ops.Run) string {
	var jobs, flows []string
	for _, c := range checks {
		jobs = append(jobs, c.Name+" ("+cmp.Or(c.Conclusion, c.Status)+")")
	}
	for _, w := range runs {
		flows = append(flows, w.Name+" ("+cmp.Or(w.Conclusion, w.Status)+")")
	}
	return "check runs seen: " + cmp.Or(strings.Join(jobs, ", "), "none") + "; workflow runs seen: " + cmp.Or(strings.Join(flows, ", "), "none")
}

// pendingEvent follows ACR-24: a run in progress extends the deadline
// (ci_progress); no run at all, or one only queued (the runner state cannot
// be read, so it counts as "no online runner"), goes to deadline_passed.
func pendingEvent(r L1Request) *model.Event {
	if !r.DeadlinePassed {
		return nil
	}
	for _, c := range r.Checks {
		if c.Status == "in_progress" {
			return &model.Event{Name: model.EventCIProgress, PR: r.PR, Head: r.Head}
		}
	}
	for _, w := range r.Runs {
		if w.Status == "in_progress" {
			return &model.Event{Name: model.EventCIProgress, PR: r.PR, Head: r.Head}
		}
	}
	return &model.Event{Name: model.EventDeadlinePassed, PR: r.PR, Head: r.Head,
		Detail: "CI never started: no L1 run in progress for the head"}
}

func readFailure(ctx context.Context, env L1Env, r L1Request) (L1Result, error) {
	runs := r.Runs
	for _, run := range runs {
		if run.Status != "completed" {
			// A rerun flips the run to queued at once, but the check runs of
			// the old attempt are still listed: that failure is stale.
			return L1Result{State: L1Pending, Event: pendingEvent(r)}, nil
		}
	}
	// D-646: GitHub lists the old attempt for a while after the rerun call.
	// Bounded, so a rerun that was refused or lost does not wait for ever.
	if r.Reruns > 0 && r.Now.Sub(r.RerunAt) < rerunShowsWithin && endedBefore(runs, r.RerunAt) {
		return L1Result{State: L1Pending, Event: pendingEvent(r)}, nil
	}
	failed := failedRuns(r.Checks)
	// Before the base_red judgement: an empty quota fails the default branch too.
	if quota, err := quotaBlocked(ctx, env, r.Call, r.Head, failed); err != nil {
		return L1Result{}, err
	} else if quota {
		return readQuota(ctx, env, r)
	}
	baseNames, err := baseFailures(ctx, env, r)
	if err != nil {
		return L1Result{}, err
	}
	transient, tests, logs, err := classify(ctx, env, r, failed, baseNames)
	if err != nil {
		return L1Result{}, err
	}
	baseRed := len(failed) > 0 && allNamed(failed, baseNames)
	// The rerun count of a head is also the base_red marker (D-449): 1 the
	// transient rerun is spent, 2 a base_red wait began, 3 the one rerun after
	// the base turned green is spent.
	// D-646: a failure older than the latest repair round was handled by it;
	// judged again it would only repeat, so the jobs are rerun instead.
	stale := !baseRed && endedBefore(runs, r.ReworkedAt)
	rerun := (transient || stale) && r.Reruns == 0
	var refusal error
	switch {
	case baseRed && r.Reruns == 1:
		if err := markRerun(ctx, r); err != nil {
			return L1Result{}, err
		}
	case !baseRed && r.Reruns == 2 && len(failed) > 0:
		rerun = true // the base is green again: the failure may be gone with it
	}
	if rerun {
		if err := markRerun(ctx, r); err != nil {
			return L1Result{}, err
		}
		if refusal, err = rerunFailed(ctx, env, r, runs); err != nil {
			return L1Result{}, err
		}
		if refusal == nil {
			return L1Result{State: L1Rerun}, nil
		}
		// GitHub will not rerun (too old, already running, run gone): the failure stands.
	}
	names, files, labels := failedChecksIn(r.Checks, runs)
	if len(names) == 0 { // a workflow that failed without any job
		names = failedRunNames(runs)
		files, labels = make([]string, len(names)), names
	}
	if len(tests) == 0 {
		tests = labels
	}
	tail := "L1 check runs failed: " + strings.Join(labels, ", ")
	if t := logTail(labelled(failed, runs), logs); t != "" {
		tail = t // redacted job log lines, headed by the job names
	}
	if refusal != nil { // appended: the repeat signature reads the first failing line
		tail += "\nforeman could not re-run the failed jobs of this head: " + refusal.Error()
	}
	return L1Result{State: L1Fail, Event: &model.Event{Name: model.EventL1Fail, Head: r.Head, PR: r.PR, FailingTests: tests, FailedChecks: names, FailedWorkflows: files,
		LogTail: tail, CI: ciTiming(runs), BaseRed: baseRed}}, nil
}

func markRerun(ctx context.Context, r L1Request) error {
	if r.MarkRerun == nil {
		return nil
	}
	return r.MarkRerun(ctx, r.Head)
}

// allNamed: every failed check run is also named in names.
func allNamed(failed []ops.CheckRun, names []string) bool {
	for _, c := range failed {
		if !slices.Contains(names, c.Name) {
			return false
		}
	}
	return true
}

// rerunShowsWithin is how long after OP-09 a listing may still show the old
// attempt.
const rerunShowsWithin = 5 * time.Minute

// endedBefore: some run failed, and every failed run is known to have ended
// before t.
func endedBefore(runs []ops.Run, t time.Time) bool {
	found := false
	for _, run := range runs {
		if !conclusionFailed(run.Conclusion) {
			continue
		}
		if run.UpdatedAt.IsZero() || !run.UpdatedAt.Before(t) {
			return false
		}
		found = true
	}
	return found
}

// rerunFailed reruns the failed jobs of every failed run (OP-09). refusal is
// set when GitHub declined the rerun (422, 409, 404: the run is too old, is
// running again or is gone); any other error is returned.
func rerunFailed(ctx context.Context, env L1Env, r L1Request, runs []ops.Run) (refusal, err error) {
	for _, run := range runs {
		if !conclusionFailed(run.Conclusion) {
			continue
		}
		err := env.Ops.RunRerunFailed(ctx, r.Call, env.Repo, run.ID)
		switch {
		case err == nil:
		case ops.IsRefusal(err):
			refusal = err
		default:
			return nil, err
		}
	}
	return refusal, nil
}

// transientConclusion: GitHub ended the job without a verdict on the code
// (cancelled, or the runner never started), so one rerun is worth a try.
func transientConclusion(c string) bool { return c == "cancelled" || c == "startup_failure" }

func failedRuns(checks []ops.CheckRun) []ops.CheckRun {
	var out []ops.CheckRun
	for _, c := range checks {
		if c.Status == "completed" && conclusionFailed(c.Conclusion) {
			out = append(out, c)
		}
	}
	return out
}

// classify reports whether every failed job looks transient, the failing
// test names read from the logs, and the cleaned, redacted logs by job ID
// (a job whose log could not be read is absent).
func classify(ctx context.Context, env L1Env, r L1Request, failed []ops.CheckRun, baseNames []string) (bool, []string, map[int64]string, error) {
	var tests []string
	logs := map[int64]string{}
	transient := len(failed) > 0
	if len(failed) == 0 { // a workflow that failed without any job: transient only when GitHub never ran it
		for _, w := range r.Runs {
			if conclusionFailed(w.Conclusion) && transientConclusion(w.Conclusion) {
				transient = true
			}
		}
	}
	for _, c := range failed {
		if transientConclusion(c.Conclusion) || slices.Contains(baseNames, c.Name) {
			continue
		}
		log, err := env.Ops.JobLogs(ctx, r.Call, env.Repo, c.ID)
		if err != nil {
			transient = false // cannot tell: report it rather than rerun blindly
			continue
		}
		text := privguard.Redact(cleanLog(string(log))) // job logs are untrusted text (C-09)
		logs[c.ID] = text
		names := faillog.FailingTests(text)
		tests = append(tests, names...)
		if len(names) > 0 && !killed(text) {
			transient = false
		}
	}
	return transient, tests, logs, nil
}

// killed: the runner killed the job (exit code 137, OOM or cancellation).
func killed(log string) bool {
	return strings.Contains(log, "exit code 137") || strings.Contains(log, "exit status 137")
}

// baseFailures lists the names of the check runs that failed on the latest
// push run of the default branch.
func baseFailures(ctx context.Context, env L1Env, r L1Request) ([]string, error) {
	if r.BaseRun == nil || r.BaseRun.Conclusion != "failure" || r.BaseRun.HeadSHA == "" {
		return nil, nil
	}
	checks, err := env.Ops.ChecksForRef(ctx, r.Call, env.Repo, r.BaseRun.HeadSHA)
	if err != nil {
		return nil, err
	}
	// D-684: jobs GitHub refused to start prove nothing about the base.
	if quota, err := quotaBlocked(ctx, env, r.Call, r.BaseRun.HeadSHA, failedRuns(checks)); err != nil || quota {
		return nil, err
	}
	return failedChecks(checks), nil
}

// L1Env is what reading L1 needs: the forge operations and the repository.
type L1Env struct {
	Ops  *ops.Ops
	Repo ops.Repo
}

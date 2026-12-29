package ops

import (
	"context"
	"log/slog"
)

// PollInput is one repository poll round (FG-7).
type PollInput struct {
	Repo       Repo
	BaseBranch string
	// Active is false when the repository has no requirement in progress;
	// polling then stops and no request is made.
	Active bool
	// Known maps PR number to the head sha seen in the previous round.
	Known map[int]string
	// Watch lists PRs in waiting(ci) or running(merge): they are re-queried
	// every round (with ETag) even if their head did not change.
	Watch map[int]bool
}

// PRDetail is the per-PR follow-up of a round.
type PRDetail struct {
	PR     PR
	Checks []CheckRun
}

// PollResult is the outcome of one round.
type PollResult struct {
	Skipped bool             // Active was false
	Open    []PR             // OP-02, all open PRs
	Details map[int]PRDetail // only PRs whose head changed or that are watched
	BaseRun *Run             // latest push run of the base branch, nil if none
	BaseRed *BaseRed         // set when any run of the latest base push sha failed (RES-BASE)
}

// Poll runs one batch round: one OP-02 list, OP-07 + OP-03 only for PRs whose
// head sha changed or that are watched, and one OP-08 for the latest push run
// of the base branch, which updates RES-BASE. All GETs are conditional.
func (o *Ops) Poll(ctx context.Context, call Call, in PollInput) (PollResult, error) {
	res := PollResult{Details: map[int]PRDetail{}}
	if !in.Active {
		res.Skipped = true
		return res, nil
	}
	open, err := o.PRListOpen(ctx, call, in.Repo)
	if err != nil {
		return res, err
	}
	res.Open = open
	for _, p := range open {
		if in.Known[p.Number] == p.Head.SHA && !in.Watch[p.Number] {
			continue
		}
		full, err := o.PRGet(ctx, call, in.Repo, p.Number)
		if err != nil {
			return res, err
		}
		checks, err := o.ChecksForRef(ctx, call, in.Repo, p.Head.SHA)
		if err != nil {
			return res, err
		}
		res.Details[p.Number] = PRDetail{PR: full, Checks: checks}
	}
	base, err := o.base(ctx, call, in.Repo, in.BaseBranch, baseRunsPage)
	if err != nil {
		return res, err
	}
	res.BaseRun, res.BaseRed = base.Latest, base.Red
	return res, nil
}

// baseRunsPage is how many of the newest base push runs one poll reads: enough
// to hold every workflow of the latest push sha. healthRunsPage is smaller so
// the response of the periodic look stays under the ETag cache's body limit
// and an unchanged branch costs no quota (D-371).
const (
	baseRunsPage   = 30
	healthRunsPage = 10
)

// BaseStatus is what one look at the push runs of a base branch found.
type BaseStatus struct {
	Latest  *Run     // newest push run, nil if the branch has none
	Red     *BaseRed // set when a run of the latest push sha failed
	Settled bool     // every run of the latest push sha completed
}

// PollBase is the periodic look at a default branch (D-371): one OP-08, with the
// same RES-BASE update and red hook as Poll.
func (o *Ops) PollBase(ctx context.Context, call Call, repo Repo, branch string) (BaseStatus, error) {
	return o.base(ctx, call, repo, branch, healthRunsPage)
}

func (o *Ops) base(ctx context.Context, call Call, repo Repo, branch string, page int) (BaseStatus, error) {
	var st BaseStatus
	runs, err := o.RunsList(ctx, call, repo, RunsFilter{Branch: branch, Event: "push", PerPage: page, Limit: page})
	if err != nil || len(runs) == 0 {
		return st, err
	}
	st.Latest, st.Red, st.Settled = &runs[0], baseRed(runs), true
	for _, r := range runs {
		if r.HeadSHA == runs[0].HeadSHA && r.Status != "completed" {
			st.Settled = false
		}
	}
	// D-684: an empty Actions quota says nothing about the code: not red (no fix
	// requirement, no notice, merge gate open) and not settled green either.
	if st.Red != nil && o.quotaRed(ctx, call, repo, *st.Red) {
		st.Red, st.Settled = nil, false
	}
	o.meters.IngestBaseHealth(repo.String(), st.Red == nil, o.clk.Now())
	if st.Red != nil {
		o.reportBaseRed(ctx, call, repo, *st.Red)
	}
	return st, nil
}

// BaseRed is a red base: the latest push sha of the base branch and its failed
// workflow runs (RES-BASE).
type BaseRed struct {
	SHA  string
	Runs []Run
}

// baseRed judges the latest push sha: runs is newest first, so the sha of
// runs[0] is the latest push. Any failed run of that sha makes the base red,
// whatever the other workflows of the sha concluded; workflows that were not
// triggered have no run and do not count (D-214 is a deploy rule, not this one).
func baseRed(runs []Run) *BaseRed {
	sha := runs[0].HeadSHA
	var red BaseRed
	for _, r := range runs {
		if r.HeadSHA == sha && !baseHealthy(r) {
			red.Runs = append(red.Runs, r)
		}
	}
	if len(red.Runs) == 0 {
		return nil
	}
	red.SHA = sha
	return &red
}

// BaseRedFunc handles a red base once per sha. A returned error means "not
// handled": the next poll calls it again.
type BaseRedFunc func(ctx context.Context, call Call, red BaseRed) error

// OnBaseRed registers fn for repo (RES-BASE: the requirement that fixes the
// red base is created from here). Poll calls it for each red sha until it
// returns nil.
func (o *Ops) OnBaseRed(repo Repo, fn BaseRedFunc) { o.baseRed.Store(repo.String(), fn) }

func (o *Ops) reportBaseRed(ctx context.Context, call Call, repo Repo, red BaseRed) {
	v, ok := o.baseRed.Load(repo.String())
	if !ok {
		return
	}
	key := repo.String() + "@" + red.SHA
	if _, done := o.baseRedDone.Load(key); done {
		return
	}
	if err := v.(BaseRedFunc)(ctx, call, red); err != nil {
		slog.Warn("forge: base red hook failed, retrying next poll", "repo", repo.String(), "sha", red.SHA, "error", err)
		return
	}
	o.baseRedDone.Store(key, true)
}

// baseHealthy: a failed run makes the base unhealthy; success and runs still
// in progress count as healthy (resources.yaml RES-BASE).
func baseHealthy(r Run) bool {
	switch r.Conclusion {
	case "failure", "timed_out", "startup_failure":
		return false
	}
	return true
}

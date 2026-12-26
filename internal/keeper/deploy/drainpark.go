package deploy

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// ResultDraining is what Deploy and Restart return for a switch that waits for
// its service to drain (D-292). It is not written to deploy.jsonl: the record
// follows when the switch has happened.
const ResultDraining = "draining"

// drainJob is a switch whose service is draining but not ready yet. It lives
// across keeper polls: Advance asks the service again each poll and runs
// finish once it may be replaced. Nothing waits inside the keeper loop, so
// pending retries and supervision go on meanwhile.
type drainJob struct {
	s        *services.Service
	manual   bool
	restart  bool
	report   bool      // a restart whose result the caller wants from Advance (D-377)
	what     string    // the owner's command, for status
	start    time.Time // when the deploy or restart began, for its record
	deadline time.Time // DrainMax after the drain was sent
	ready    func(ctx context.Context) bool
	// finish does the switch (or restart) and returns the outcome; Advance
	// then resumes the service. It runs under mu.
	finish func(ctx context.Context) Result
}

// park keeps job until Advance finds its service ready.
func (d *Deployer) park(job *drainJob) Result {
	if d.parked == nil {
		d.parked = map[string]*drainJob{}
	}
	d.parked[job.s.Name] = job
	return Result{Service: job.s.Name, Result: ResultDraining}
}

// Switching reports whether a switch or restart still waits for its drain. Its
// wait lives in memory only, so keeper does not re-execute meanwhile (D-574).
func (d *Deployer) Switching() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.parked) > 0
}

// Advance asks each draining service again and finishes the switches whose
// service is ready (or whose deadline has passed). It returns the results of
// the deploys it finished; a restart is recorded and notified but leaves the
// keeper's pending deploys alone.
func (d *Deployer) Advance(ctx context.Context) []Result {
	d.mu.Lock()
	defer d.mu.Unlock()
	names := make([]string, 0, len(d.parked))
	for n := range d.parked {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Result
	for _, n := range names {
		job := d.parked[n]
		d.busyWhat = job.what
		if ctx.Err() != nil || !job.ready(ctx) {
			continue
		}
		delete(d.parked, n)
		done := supervise.Long(d.Home, d.Clock, job.s.LongestDeploy(false))
		r := job.finish(ctx)
		d.resume(ctx, job.s)
		done()
		r.Manual = job.manual
		record(job.s, r, job.start, d.Clock.Now())
		delete(d.busyWaits, n)
		clearPending(job.s) // the wait is over now
		if !job.restart || job.report {
			out = append(out, r)
		}
		if q, ok := d.queued[n]; ok { // a request that arrived during the drain runs now (D-312)
			delete(d.queued, n)
			out = append(out, d.deployLocked(ctx, []*services.Service{job.s}, q.sha, q.manual)...)
		}
	}
	return out
}

// queuedDeploy is the newest deploy request that arrived while its service's
// previous switch waited for a drain.
type queuedDeploy struct {
	sha    string
	manual bool
}

// queueDeploy keeps a deploy request for a service whose switch is parked; the
// newest target wins, and one manual request keeps the batch manual. It is
// reported as draining so Deploy neither records nor clears the parked wait.
func (d *Deployer) queueDeploy(s *services.Service, sha string, manual bool) Result {
	if d.queued == nil {
		d.queued = map[string]queuedDeploy{}
	}
	q := d.queued[s.Name]
	d.queued[s.Name] = queuedDeploy{sha: sha, manual: manual || q.manual}
	d.notify("服务 %s 的部署请求 %s 已排队：上一次部署或重启仍在等服务空闲或排空，结束后自动执行（多个请求以最新为准）", s.Name, short(sha))
	return Result{Service: s.Name, Result: ResultDraining, Detail: "排队"}
}

// afterDrain is the tail of a deploy once its service may be replaced:
// migration, then the switch.
func (d *Deployer) afterDrain(ctx context.Context, s *services.Service, res Result, sha string, manual bool) Result {
	if err := d.beforeSwitch(ctx, s, res.From, sha); err != nil {
		res.Detail = err.Error()
		d.notify("服务 %s 部署失败（未切换）：%s", s.Name, res.Detail)
		// The owner's deploy that the migration stopped is asked again, not forgotten.
		var me *migrationError
		res.Hold = manual && errors.As(err, &me)
		return res
	}
	return d.switchTo(ctx, s, res, sha)
}

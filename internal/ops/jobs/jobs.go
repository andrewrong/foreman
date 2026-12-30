// Package jobs runs the scheduled jobs of foremand (D-693): owner programs at a
// local time of day, instead of launchd. gocron decides when a job runs; this
// package keeps what a restart must know, runs the program and tells the owner.
package jobs

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-co-op/gocron/v2"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	metaPrefix     = "job."
	staleSuffix    = ".stale" // when the stale note was last about the job
	watchName      = ""       // the watch among the jobs; no configured job has it
	defaultTimeout = time.Hour
	watchEvery     = time.Hour // how often the last success is looked at
	stopTimeout    = 30 * time.Second

	resultOK          = "ok"
	resultFailed      = "failed"
	resultTimeout     = "timeout"
	resultUnstarted   = "unstarted"
	resultInterrupted = "interrupted"
)

// state is what global.db keeps of a job, so that a restart neither repeats a
// slot nor loses it. gocron keeps nothing across a restart.
type state struct {
	Since   time.Time `json:"since"` // when the daemon first saw the job
	Start   time.Time `json:"start"` // of the last run
	Success time.Time `json:"success"`
	Running bool      `json:"running"`
	Result  string    `json:"result"`
	Code    int       `json:"code"`
}

// Runner holds the daemon's scheduler.
type Runner struct {
	mu    sync.Mutex // guards the fields below, and one open note per job
	cfg   []schema.Job
	sched gocron.Scheduler // nil: no job is configured
	jobs  map[string]gocron.Job
	env   env

	// a test's: how often the watch looks, and that it has looked
	every   time.Duration
	checked func()
}

// env is what the jobs work with.
type env struct {
	home       string // FOREMAN_HOME
	meta, work *sqlite.DB
	clk        clock.Clock
	log        func(string) // the daemon's log; never given a job's output
}

// Start schedules the jobs, once. A job whose slot passed while no daemon ran it
// is run now. ctx ends with the daemon and then kills the jobs that run; Stop
// waits for them.
func (r *Runner) Start(ctx context.Context, cfg []schema.Job, home string, meta, work *sqlite.DB, clk clock.Clock, log func(string)) {
	r.mu.Lock()
	r.cfg, r.jobs, r.env = slices.Clone(cfg), map[string]gocron.Job{}, env{home: home, meta: meta, work: work, clk: clk, log: log}
	r.mu.Unlock()
	if len(cfg) == 0 {
		return
	}
	options := []gocron.SchedulerOption{gocron.WithLocation(clk.Now().Location()), gocron.WithStopTimeout(stopTimeout)}
	if clk != clock.Real() { // the daemon itself keeps gocron's own clock
		options = append(options, gocron.WithClock(bridge{c: clk}))
	}
	sched, err := gocron.NewScheduler(options...)
	if err != nil {
		log("scheduled jobs off: " + err.Error())
		return
	}
	for _, j := range cfg {
		if err := r.add(ctx, sched, j); err != nil {
			log("job " + j.Name + " not scheduled: " + err.Error())
		}
	}
	watch, err := sched.NewJob(gocron.DurationJob(cmp.Or(r.every, watchEvery)), gocron.NewTask(func() { r.watch(ctx) }),
		gocron.WithSingletonMode(gocron.LimitModeReschedule))
	if err == nil {
		r.mu.Lock()
		r.jobs[watchName] = watch
		r.mu.Unlock()
	} else {
		log("scheduled jobs: no watch on late successes: " + err.Error())
	}
	sched.Start()
	r.mu.Lock()
	r.sched = sched
	r.mu.Unlock()
	for _, j := range cfg {
		r.catchUp(ctx, j)
	}
}

// Stop ends the scheduling and waits for the runs in flight.
func (r *Runner) Stop() {
	r.mu.Lock()
	sched, log := r.sched, r.env.log
	r.mu.Unlock()
	if sched == nil {
		return
	}
	if err := sched.Shutdown(); err != nil {
		log("scheduled jobs: stop: " + err.Error())
	}
}

// add notes what a dead daemon left and schedules the job.
func (r *Runner) add(ctx context.Context, sched gocron.Scheduler, j schema.Job) error {
	var st state
	if err := r.env.meta.LoadMeta(ctx, metaPrefix+j.Name, &st); err != nil {
		return err
	}
	if st.Since.IsZero() {
		st.Since = r.env.clk.Now() // a new job waits for its next slot
	}
	if st.Running { // the daemon died while it ran
		st.Running, st.Result = false, resultInterrupted
		r.tell(ctx, j, failureText(j, st, outcome{result: resultInterrupted}))
	}
	if err := r.env.meta.SaveMeta(ctx, metaPrefix+j.Name, st); err != nil {
		return err
	}
	at, err := time.Parse("15:04", j.At) // checked when the config was read
	if err != nil {
		return err
	}
	atTimes := gocron.NewAtTimes(gocron.NewAtTime(uint(at.Hour()), uint(at.Minute()), 0))
	when := gocron.DailyJob(1, atTimes)
	for d := time.Sunday; d <= time.Saturday; d++ {
		if strings.EqualFold(d.String(), j.Weekday) {
			when = gocron.WeeklyJob(1, gocron.NewWeekdays(d), atTimes)
		}
	}
	// Not gocron's singleton mode: it counts a run as on until the function has
	// returned, and drops a slot that comes after the result is logged (D-698).
	var busy atomic.Bool
	task := func(ctx context.Context) {
		if !busy.CompareAndSwap(false, true) {
			r.env.log("job " + j.Name + ": still running, slot skipped")
			return
		}
		result := r.run(ctx, j)
		busy.Store(false)
		if result != "" {
			r.env.log("job " + j.Name + ": " + result) // last: everything is saved
		}
	}
	job, err := sched.NewJob(when, gocron.NewTask(task), gocron.WithContext(ctx))
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.jobs[j.Name] = job
	r.mu.Unlock()
	return nil
}

// catchUp runs the job now when its last slot came after its last run.
func (r *Runner) catchUp(ctx context.Context, j schema.Job) {
	job, next := r.next(j.Name)
	var st state
	if job == nil || next.IsZero() || r.env.meta.LoadMeta(ctx, metaPrefix+j.Name, &st) != nil {
		return
	}
	if slot := next.AddDate(0, 0, -days(j)); slot.After(st.Since) && slot.After(st.Start) {
		r.env.log("job " + j.Name + ": slot missed, running now")
		if err := job.RunNow(); err != nil {
			r.env.log("job " + j.Name + ": " + err.Error())
		}
	}
}

// next is the job and its next slot after now.
func (r *Runner) next(name string) (gocron.Job, time.Time) {
	r.mu.Lock()
	job := r.jobs[name]
	r.mu.Unlock()
	if job == nil {
		return nil, time.Time{}
	}
	// While a run is on, gocron still lists the slot that started it.
	runs, err := job.NextRuns(2)
	if err != nil {
		return job, time.Time{}
	}
	now := r.env.clk.Now()
	for _, t := range runs {
		if t.After(now) {
			return job, t.In(now.Location())
		}
	}
	return job, time.Time{}
}

// run is one run of a job; the caller never has two of one job at a time. It
// returns the result, or nothing when the program was not run.
func (r *Runner) run(ctx context.Context, j schema.Job) string {
	e, saved := r.env, context.WithoutCancel(ctx)
	key := metaPrefix + j.Name
	var st state
	if err := e.meta.LoadMeta(saved, key, &st); err != nil {
		e.log("job " + j.Name + ": not run: " + err.Error())
		return ""
	}
	st.Start, st.Running = e.clk.Now(), true
	if err := e.meta.SaveMeta(saved, key, st); err != nil {
		e.log("job " + j.Name + ": not run: " + err.Error())
		return ""
	}
	limit := j.Timeout.D()
	if limit <= 0 {
		limit = defaultTimeout
	}
	run, cancel := clock.WithTimeout(ctx, e.clk, limit)
	defer cancel()
	e.log("job " + j.Name + ": started")
	o := execute(ctx, run, j)

	logFile := filepath.Join(e.home, logName(j.Name))
	err := os.MkdirAll(filepath.Dir(logFile), 0o700)
	if err == nil {
		err = os.WriteFile(logFile, o.output, 0o600)
	}
	if err != nil {
		e.log("job " + j.Name + ": output not kept: " + err.Error())
	}
	st.Running, st.Result, st.Code = false, o.result, o.code
	if o.result == resultOK {
		st.Success = e.clk.Now()
	} else {
		r.tell(saved, j, failureText(j, st, o))
	}
	if err := e.meta.SaveMeta(saved, key, st); err != nil {
		e.log("job " + j.Name + ": " + err.Error())
	}
	return o.result
}

// watch notes a job with no success for two periods, at most once a period. A
// run that began within the last period may still succeed.
func (r *Runner) watch(ctx context.Context) {
	e, now := r.env, r.env.clk.Now()
	if r.checked != nil {
		defer r.checked()
	}
	for _, j := range r.cfg {
		var st state
		var noted time.Time
		if e.meta.LoadMeta(ctx, metaPrefix+j.Name, &st) != nil || e.meta.LoadMeta(ctx, metaPrefix+j.Name+staleSuffix, &noted) != nil {
			continue
		}
		since := st.Success
		if since.IsZero() {
			since = st.Since
		}
		if st.Running && now.Before(st.Start.AddDate(0, 0, days(j))) || now.Before(noted.AddDate(0, 0, days(j))) ||
			!now.After(since.AddDate(0, 0, 2*days(j))) || !r.tell(ctx, j, staleText(j, st)) {
			continue
		}
		if err := e.meta.SaveMeta(ctx, metaPrefix+j.Name+staleSuffix, now); err != nil {
			e.log("job " + j.Name + ": " + err.Error())
		}
	}
}

func logName(job string) string { return filepath.Join("logs", "jobs", job+".log") }

// days is the job's period.
func days(j schema.Job) int {
	if j.Weekday != "" {
		return 7
	}
	return 1
}

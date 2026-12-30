// Package jobs runs the scheduled jobs of foremand (D-693): owner programs at a
// local time of day, instead of launchd. Nothing waits for them.
package jobs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	metaPrefix     = "job."
	defaultTimeout = time.Hour

	resultOK          = "ok"
	resultFailed      = "failed"
	resultTimeout     = "timeout"
	resultUnstarted   = "unstarted"
	resultInterrupted = "interrupted"
)

// state is what global.db keeps of a job, so that a restart neither repeats a
// slot nor loses it.
type state struct {
	Since     time.Time `json:"since"` // when the daemon first saw the job
	Slot      time.Time `json:"slot"`  // the last slot used up
	Start     time.Time `json:"start"`
	Success   time.Time `json:"success"`
	Running   bool      `json:"running"`
	Result    string    `json:"result"`
	Code      int       `json:"code"`
	StaleSlot time.Time `json:"stale_slot"` // the slot the stale note was last about
}

// Runner starts the due jobs off the caller's goroutine, one run of a job at a
// time.
type Runner struct {
	mu   sync.Mutex // guards the fields below and the saved states
	busy map[string]bool
	cfg  []schema.Job
	clk  clock.Clock
}

// env is what one Tick works with.
type env struct {
	home       string // FOREMAN_HOME
	meta, work *sqlite.DB
	clk        clock.Clock
	log        func(string) // the daemon's log; never given a job's output
}

// Tick starts every job whose slot has come. ctx ends with the daemon and then
// kills the jobs that run; wg is done once their outcome is saved.
func (r *Runner) Tick(ctx context.Context, cfg []schema.Job, home string, meta, work *sqlite.DB, clk clock.Clock, wg *sync.WaitGroup, log func(string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg, r.clk = slices.Clone(cfg), clk
	if r.busy == nil {
		r.busy = map[string]bool{}
	}
	e := env{home: home, meta: meta, work: work, clk: clk, log: log}
	for _, j := range cfg {
		if ctx.Err() != nil {
			return
		}
		if err := r.tick(ctx, e, j, wg); err != nil {
			log("job " + j.Name + ": " + err.Error())
		}
	}
}

func (r *Runner) tick(ctx context.Context, e env, j schema.Job, wg *sync.WaitGroup) error {
	var st state
	if err := e.meta.LoadMeta(ctx, metaPrefix+j.Name, &st); err != nil {
		return err
	}
	now, busy := e.clk.Now(), r.busy[j.Name]
	slot := lastSlot(j, now)
	switch {
	case st.Since.IsZero(): // a new job waits for its next slot
		st = state{Since: now, Slot: slot}
	case !busy && st.Running: // the daemon died while it ran
		st.Running, st.Result = false, resultInterrupted
		e.tell(ctx, j, failureText(j, st, outcome{result: resultInterrupted}))
	case !busy && slot.After(st.Slot):
		st.Slot, st.Start, st.Running = slot, now, true
		if err := e.meta.SaveMeta(ctx, metaPrefix+j.Name, st); err != nil {
			return err
		}
		r.start(ctx, e, j, wg)
		return nil
	default:
		if !stale(j, st, busy, slot, now) || !e.tell(ctx, j, staleText(j, st, busy)) {
			return nil
		}
		st.StaleSlot = slot
	}
	return e.meta.SaveMeta(ctx, metaPrefix+j.Name, st)
}

// start runs the job on its own goroutine; r.mu is held.
func (r *Runner) start(ctx context.Context, e env, j schema.Job, wg *sync.WaitGroup) {
	r.busy[j.Name] = true
	limit := j.Timeout.D()
	if limit <= 0 {
		limit = defaultTimeout
	}
	// The timer exists before Tick returns, so a fake clock sees it.
	run, cancel := clock.WithTimeout(ctx, e.clk, limit)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		e.log("job " + j.Name + ": started")
		o := execute(ctx, run, j)
		r.finish(context.WithoutCancel(ctx), e, j, o)
	}()
}

// finish saves the outcome and tells the owner about a bad one.
func (r *Runner) finish(ctx context.Context, e env, j schema.Job, o outcome) {
	e.log("job " + j.Name + ": " + o.result)
	logFile := filepath.Join(e.home, logName(j.Name))
	err := os.MkdirAll(filepath.Dir(logFile), 0o700)
	if err == nil {
		err = os.WriteFile(logFile, o.output, 0o600)
	}
	if err != nil {
		e.log("job " + j.Name + ": output not kept: " + err.Error())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	defer delete(r.busy, j.Name)
	var st state
	if err := e.meta.LoadMeta(ctx, metaPrefix+j.Name, &st); err != nil {
		e.log("job " + j.Name + ": " + err.Error())
		return
	}
	st.Running, st.Result, st.Code = false, o.result, o.code
	if o.result == resultOK {
		st.Success = e.clk.Now()
	} else {
		e.tell(ctx, j, failureText(j, st, o))
	}
	if err := e.meta.SaveMeta(ctx, metaPrefix+j.Name, st); err != nil {
		e.log("job " + j.Name + ": " + err.Error())
	}
}

func logName(job string) string { return filepath.Join("logs", "jobs", job+".log") }

// period is the time between two slots of the job, in days.
func period(j schema.Job) int {
	if j.Weekday != "" {
		return 7
	}
	return 1
}

// lastSlot is the latest scheduled instant at or before now, in now's location.
func lastSlot(j schema.Job, now time.Time) time.Time {
	at, _ := time.Parse("15:04", j.At) // checked when the config was read
	t := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	if t.After(now) {
		t = t.AddDate(0, 0, -1)
	}
	for j.Weekday != "" && !strings.EqualFold(t.Weekday().String(), j.Weekday) {
		t = t.AddDate(0, 0, -1)
	}
	return t
}

// stale says that no run has succeeded for two periods, and that this slot has
// not been told. A run that began within the last period may still succeed.
func stale(j schema.Job, st state, busy bool, slot, now time.Time) bool {
	since := st.Success
	if since.IsZero() {
		since = st.Since
	}
	if st.StaleSlot.Equal(slot) || busy && now.Before(st.Start.AddDate(0, 0, period(j))) {
		return false
	}
	return now.After(since.AddDate(0, 0, 2*period(j)))
}

package decide

import "time"

// DefaultQueued is how long a step may sit queued before alert_starved (S09).
const DefaultQueued = time.Hour

// Deadlines are the durations behind the deadline column (state-machine.yaml
// dims.waiting_reasons). Zero values take the defaults below.
type Deadlines struct {
	Queued       time.Duration // queued longer than this: alert_starved (S09), default 1h (D-153)
	Running      time.Duration // a running Run's deadline, default 60m
	QuotaUnknown time.Duration // waiting(quota) without a known reset time, default 30m
	QuotaMargin  time.Duration // added to resets_at, default 5m
	Infra        []time.Duration
	Access       time.Duration // default 10m
	Rescue       time.Duration // rescuer deadline (S25, H12), default 30m (D-153)
	CI           time.Duration // default 35m
	AskReminder  time.Duration // owner ask: one reminder after this, default 4h (D-153)
	Parked       time.Duration // parked reminder period, default 1d (D-153)
	StarvedAlert time.Duration // alert_starved dedupe window, default 6h
}

// Config is what the effect executors need beyond the database.
type Config struct {
	Models       map[string]string // role -> model; defaults follow skills.yaml
	RetryUpgrade string            // coder model after check_fail/review_rounds reach cap-1 (D-044), default empty = no upgrade (D-220)
	Harness      string            // Run.harness of AI roles, default claude
	RunsDir      string            // Run.dir = RunsDir/<run id>, default "runs"
	ConfigRev    int               // Run.config_rev
	Deadlines    Deadlines
	DefaultFlow  string // flow of a submitted requirement that names none: legacy (default) or blueprint (D-232)
}

// WithDefaults returns c with every zero field replaced by its default.
func (c Config) WithDefaults() Config {
	models := map[string]string{"planner": "opus", "coder": "sonnet", "reviewer": "opus",
		"rescuer": "opus", "diagnoser": "opus", "intake": "sonnet", "improver": "opus"}
	for k, v := range c.Models {
		models[k] = v
	}
	c.Models = models
	if c.Harness == "" {
		c.Harness = "claude"
	}
	if c.RunsDir == "" {
		c.RunsDir = "runs"
	}
	d := &c.Deadlines
	def := func(p *time.Duration, v time.Duration) {
		if *p == 0 {
			*p = v
		}
	}
	def(&d.Queued, DefaultQueued)
	def(&d.Running, 60*time.Minute)
	def(&d.QuotaUnknown, 30*time.Minute)
	def(&d.QuotaMargin, 5*time.Minute)
	def(&d.Access, 10*time.Minute)
	def(&d.Rescue, 30*time.Minute)
	def(&d.CI, 35*time.Minute)
	def(&d.AskReminder, 4*time.Hour)
	def(&d.Parked, 24*time.Hour)
	def(&d.StarvedAlert, 6*time.Hour)
	if len(d.Infra) == 0 {
		d.Infra = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	}
	return c
}

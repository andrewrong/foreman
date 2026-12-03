package decide

import "time"

// DefaultQueued is how long a step may sit queued before alert_starved.
const DefaultQueued = time.Hour

// Deadlines are the durations the app wires from its config. Zero values take
// the defaults below.
type Deadlines struct {
	Queued       time.Duration // queued longer than this: alert_starved, default 1h (D-153)
	Running      time.Duration // a running Run's deadline, default 60m
	QuotaUnknown time.Duration // waiting(quota) without a known reset time, default 30m
	QuotaMargin  time.Duration // added to resets_at, default 5m
	Infra        []time.Duration
	Access       time.Duration // default 10m
	CI           time.Duration // default 35m
	AskReminder  time.Duration // owner ask: one reminder after this, default 4h (D-153)
	Parked       time.Duration // parked reminder period, default 1d (D-153)
	StarvedAlert time.Duration // alert_starved dedupe window, default 6h
}

// Config is what the writers of package state need beyond the database.
type Config struct {
	Models       map[string]string // role -> model; defaults follow skills.yaml
	RetryUpgrade string            // coder model after check_fail/review_rounds reach cap-1 (D-044), default empty = no upgrade (D-220)
	Harness      string            // Run.harness of AI roles, default claude
	RunsDir      string            // Run.dir = RunsDir/<run id>, default "runs"
	ConfigRev    int               // Run.config_rev
	Deadlines    Deadlines
	DefaultFlow  string // flow of a submitted requirement that names none: blueprint (default); legacy is refused (D-260)
}

// WithDefaults returns c with every zero field replaced by its default.
func (c Config) WithDefaults() Config {
	models := map[string]string{"coder": "sonnet", "reviewer": "opus",
		"diagnoser": "opus", "intake": "sonnet", "improver": "opus"}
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
	def(&d.CI, 35*time.Minute)
	def(&d.AskReminder, 4*time.Hour)
	def(&d.Parked, 24*time.Hour)
	def(&d.StarvedAlert, 6*time.Hour)
	if len(d.Infra) == 0 {
		d.Infra = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	}
	return c
}

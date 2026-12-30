package schema

import (
	"path/filepath"
	"regexp"
	"time"
)

// Job is one program foremand runs on a schedule of its own (D-693).
type Job struct {
	Name    string            `toml:"name"`
	Program string            `toml:"program"` // absolute path
	Args    []string          `toml:"args"`
	At      string            `toml:"at"`      // local time of day, HH:MM
	Weekday string            `toml:"weekday"` // "monday".."sunday"; empty: every day
	Timeout Duration          `toml:"timeout"` // zero: one hour
	Env     map[string]string `toml:"env"`     // added to the job's small base environment
}

var (
	jobName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	jobEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	jobWeekday = regexp.MustCompile(`^((mon|tues|wednes|thurs|fri|satur|sun)day)?$`)
)

// jobs checks the scheduled jobs (D-693).
func (c *checker) jobs(jobs []Job) {
	seen := map[string]bool{}
	for _, j := range jobs {
		if !jobName.MatchString(j.Name) || seen[j.Name] {
			c.bad("jobs.name", "%q is missing, repeated or not lower-case letters, digits and -", j.Name)
		}
		seen[j.Name] = true
		if !filepath.IsAbs(j.Program) {
			c.bad("jobs.program", "%s: must be an absolute path", j.Name)
		}
		if t, err := time.Parse("15:04", j.At); err != nil || t.Format("15:04") != j.At {
			c.bad("jobs.at", "%s: %q is not a HH:MM time", j.Name, j.At)
		}
		if !jobWeekday.MatchString(j.Weekday) {
			c.bad("jobs.weekday", "%s: %q is not monday..sunday", j.Name, j.Weekday)
		}
		if d := j.Timeout.D(); d < 0 || d > 24*time.Hour {
			c.bad("jobs.timeout", "%s: %s out of range [0, 24h]", j.Name, d)
		}
		for k := range j.Env {
			if !jobEnvName.MatchString(k) {
				c.bad("jobs.env", "%s: %q is not a variable name", j.Name, k)
			}
		}
	}
}

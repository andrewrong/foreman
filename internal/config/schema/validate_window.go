package schema

import "time"

// window checks [window] (D-426): every limit has a range, so a typo cannot
// turn the daemon's capability into an unbounded one.
func (c *checker) window(p *Project) {
	w := p.Window
	c.rangeInt("window.agy_max_prompt_bytes", w.AgyMaxPromptBytes, 1, 921600)
	if d := w.AgyTimeout.D(); d < time.Second || d > 15*time.Minute {
		c.bad("window.agy_timeout", "%s out of range [1s, 15m]", d)
	}
	c.rangeInt("window.agy_per_hour", w.AgyPerHour, 1, 600)
}

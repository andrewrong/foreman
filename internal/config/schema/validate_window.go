package schema

import "time"

// window checks [window] (D-426): every limit has a range, so a typo cannot
// turn the daemon's capability into an unbounded one.
func (c *checker) window(p *Project) {
	w := p.Window
	c.rangeInt("window.gemini_max_prompt_bytes", w.GeminiMaxPromptBytes, 1, 1000000)
	if d := w.GeminiTimeout.D(); d < time.Second || d > 15*time.Minute {
		c.bad("window.gemini_timeout", "%s out of range [1s, 15m]", d)
	}
	c.rangeInt("window.gemini_per_hour", w.GeminiPerHour, 1, 600)
}

package schema

import (
	"path/filepath"
	"time"
)

// The checks of the daemon's own upkeep settings in runtime.toml: the tool
// release watch hook (D-536) and the stale-worktree sweep (D-450).

// tools checks the post-install hook argv (D-536): the program is run without a
// shell and without a PATH search, so it must be an absolute path.
func (c *checker) tools(t Tools) {
	for i, a := range t.PostInstall {
		switch {
		case a == "":
			c.bad("tools.post_install", "element %d is empty", i)
		case i == 0 && !filepath.IsAbs(a):
			c.bad("tools.post_install", "%q must be an absolute path (no shell, no PATH search)", a)
		}
	}
}

// sweep checks the worktree sweep intervals (D-450).
func (c *checker) sweep(w WorktreeSweep) {
	if d := w.Interval.D(); d < time.Minute || d > 24*time.Hour {
		c.bad("worktree_sweep.interval", "%s out of range [1m, 24h]", d)
	}
	if d := w.Idle.D(); d < time.Minute || d > 30*24*time.Hour {
		c.bad("worktree_sweep.idle", "%s out of range [1m, 30d]", d)
	}
	for _, r := range w.Repos {
		if !filepath.IsAbs(r) {
			c.bad("worktree_sweep.repos", "%q must be an absolute path", r)
		}
	}
}

// privacyReview checks the daily privacy review (D-660); an empty program is off.
func (c *checker) privacyReview(p PrivacyReview) {
	if t, err := time.Parse("15:04", p.At); err != nil || t.Format("15:04") != p.At {
		c.bad("privacy_review.at", "%q is not a HH:MM time", p.At)
	}
	if p.Program == "" {
		return
	}
	if !filepath.IsAbs(p.Program) {
		c.bad("privacy_review.program", "must be an absolute path")
	}
	if !filepath.IsAbs(p.Home) {
		c.bad("privacy_review.home", "must be an absolute path")
	}
}

// dockerPrune checks the image prune interval (D-602).
func (c *checker) dockerPrune(d DockerPrune) {
	if v := d.Interval.D(); v < time.Hour || v > 90*24*time.Hour {
		c.bad("docker_prune.interval", "%s out of range [1h, 90d]", v)
	}
}

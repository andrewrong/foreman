package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// pending is a deploy that has to wait (CI not done, service busy, outside the
// deploy window) and is tried again every RetryEvery. since is when the new
// version began to wait.
type pending struct {
	since, next time.Time
	limit       time.Duration
	why         string
	// wait is what the last try waited for (Result.Wait); starts is when each
	// kind with a limit was first waited for. A start is never reset while the
	// record lives, so alternating waits do not extend a limit (D-370).
	wait   string
	starts map[string]time.Time
	// busySince is when the service first turned busy for this wait; it is
	// persisted so a keeper re-exec does not restart the busy_max clock.
	busySince time.Time
	// target is the commit the last gate refusal was about (D-625); a retry of
	// the head asks for "" and inherits it, so one refusal is logged once.
	target string
}

// pendingFile is <service dir>/run/pending.json: the wait outlives a keeper
// restart, so a merge that is still waiting is neither forgotten nor shown as
// done, and `foreman status` can say what it waits for.
type pendingFile struct {
	Since        time.Time `json:"since"`
	Why          string    `json:"why"`
	LimitSeconds int64     `json:"limit_seconds"`
	// Manual is what the owner's own command is doing ("部署 abc12345",
	// "重启 abc12345") while it waits in the keeper; empty for an automatic wait.
	Manual string `json:"manual,omitempty"`
	// BusySince is the start of the busy_check wait (D-213), zero when none.
	BusySince time.Time            `json:"busy_since,omitzero"`
	Wait      string               `json:"wait,omitempty"`
	Starts    map[string]time.Time `json:"starts,omitempty"`
}

// waitFor notes what the last try waited for; limit zero means RetryFor,
// except for a busy wait, which has none.
func (p *pending) waitFor(wait string, limit time.Duration, now time.Time) {
	p.wait, p.limit = wait, limit
	if wait == waitBusy {
		return
	}
	if limit <= 0 {
		p.limit = RetryFor
	}
	if p.starts == nil {
		p.starts = map[string]time.Time{}
	}
	if p.starts[wait].IsZero() {
		p.starts[wait] = now
	}
}

// expired says the current wait has used up its limit. A busy wait never
// does: after busy_max the next try deploys (D-213).
func (p *pending) expired(now time.Time) bool {
	if p.wait == waitBusy {
		return false
	}
	start, ok := p.starts[p.wait]
	if !ok {
		start = p.since
	}
	return now.Sub(start) > p.limit
}

func pendingPath(s *services.Service) string { return filepath.Join(s.Dir, "run", "pending.json") }

func savePending(s *services.Service, p *pending) {
	writePending(s, pendingFile{Since: p.since, Why: p.why, LimitSeconds: int64(p.limit / time.Second),
		BusySince: p.busySince, Wait: p.wait, Starts: p.starts})
}

func writePending(s *services.Service, f pendingFile) {
	_ = os.MkdirAll(filepath.Dir(pendingPath(s)), 0o700)
	raw, _ := json.Marshal(f)
	_ = os.WriteFile(pendingPath(s), raw, 0o600)
}

func clearPending(s *services.Service) { _ = os.Remove(pendingPath(s)) }

// showWait records, for `foreman status`, what a deploy or restart that is
// blocking in the keeper waits for (busy service, drain). It reuses the
// pending file: an automatic wait keeps its since and limit.
func (d *Deployer) showWait(s *services.Service, why string, manual bool) {
	f, _ := readPending(s)
	if f.Since.IsZero() {
		f.Since = d.Clock.Now()
	}
	f.Why, f.Manual = why, ""
	if manual {
		f.Manual = d.busyWhat
	}
	writePending(s, f)
}

// clearManualWait removes the status line of a manual command that is over.
func clearManualWait(s *services.Service) {
	if f, ok := readPending(s); ok && f.Manual != "" {
		clearPending(s)
	}
}

func readPending(s *services.Service) (pendingFile, bool) {
	raw, err := os.ReadFile(pendingPath(s))
	var f pendingFile
	if err != nil || json.Unmarshal(raw, &f) != nil {
		return f, false
	}
	return f, true
}

// loadPending restores the waiting deploys of all after a keeper restart; each
// is tried at the next poll.
func (k *Keeper) loadPending(all []*services.Service) {
	for _, s := range all {
		f, ok := readPending(s)
		if !ok {
			continue
		}
		if f.Manual != "" { // the owner's command died with the keeper that ran it
			clearPending(s)
			k.notify("服务 %s 的手动%s没有执行：keeper 在它等待时退出了，需要的话请重新提交", s.Name, f.Manual)
			continue
		}
		if k.pend == nil {
			k.pend = map[string]*pending{}
		}
		limit := time.Duration(f.LimitSeconds) * time.Second
		if limit <= 0 && f.Wait != waitBusy {
			limit = RetryFor
		}
		k.pend[s.Name] = &pending{since: f.Since, next: k.Clock.Now(), limit: limit, why: f.Why, busySince: f.BusySince, wait: f.Wait, starts: f.Starts}
	}
}

package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// pending is a deploy that has to wait (CI not done, service busy, outside the
// deploy window) and is tried again every RetryEvery until limit has passed.
type pending struct {
	since, next time.Time
	limit       time.Duration
	why         string
	// busySince is when the service first turned busy for this wait; it is
	// persisted so a keeper re-exec does not restart the busy_max clock.
	busySince time.Time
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
	BusySince time.Time `json:"busy_since,omitzero"`
}

func pendingPath(s *services.Service) string { return filepath.Join(s.Dir, "run", "pending.json") }

func savePending(s *services.Service, p *pending) {
	_ = os.MkdirAll(filepath.Dir(pendingPath(s)), 0o700)
	raw, _ := json.Marshal(pendingFile{Since: p.since, Why: p.why, LimitSeconds: int64(p.limit / time.Second), BusySince: p.busySince})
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
	_ = os.MkdirAll(filepath.Dir(pendingPath(s)), 0o700)
	raw, _ := json.Marshal(f)
	_ = os.WriteFile(pendingPath(s), raw, 0o600)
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
			continue
		}
		if k.pend == nil {
			k.pend = map[string]*pending{}
		}
		limit := time.Duration(f.LimitSeconds) * time.Second
		if limit <= 0 {
			limit = RetryFor
		}
		k.pend[s.Name] = &pending{since: f.Since, next: k.Clock.Now(), limit: limit, why: f.Why, busySince: f.BusySince}
	}
}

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
}

// pendingFile is <service dir>/run/pending.json: the wait outlives a keeper
// restart, so a merge that is still waiting is neither forgotten nor shown as
// done, and `foreman status` can say what it waits for.
type pendingFile struct {
	Since        time.Time `json:"since"`
	Why          string    `json:"why"`
	LimitSeconds int64     `json:"limit_seconds"`
}

func pendingPath(s *services.Service) string { return filepath.Join(s.Dir, "run", "pending.json") }

func savePending(s *services.Service, p *pending) {
	_ = os.MkdirAll(filepath.Dir(pendingPath(s)), 0o700)
	raw, _ := json.Marshal(pendingFile{Since: p.since, Why: p.why, LimitSeconds: int64(p.limit / time.Second)})
	_ = os.WriteFile(pendingPath(s), raw, 0o600)
}

func clearPending(s *services.Service) { _ = os.Remove(pendingPath(s)) }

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
		if k.pend == nil {
			k.pend = map[string]*pending{}
		}
		limit := time.Duration(f.LimitSeconds) * time.Second
		if limit <= 0 {
			limit = RetryFor
		}
		k.pend[s.Name] = &pending{since: f.Since, next: k.Clock.Now(), limit: limit, why: f.Why}
	}
}

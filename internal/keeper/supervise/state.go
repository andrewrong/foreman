package supervise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// StateFileName is the record under <service dir>/run that exists only while
// the keeper sees the service as unavailable (D-326).
const StateFileName = "state.json"

// Reasons a service is unavailable.
const (
	ReasonHealth = "health" // health check failing
	ReasonStart  = "start"  // crash looping, start failing or waiting for the backoff restart
)

// State is why a service is unavailable, since when, and (for ReasonStart)
// when the keeper tries again (zero: no restart is scheduled).
type State struct {
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
	Next   time.Time `json:"next,omitempty"`
}

func statePath(dir string) string { return filepath.Join(dir, "run", StateFileName) }

// ReadState returns the published unavailable state of the service in dir.
func ReadState(dir string) (State, bool) {
	raw, err := os.ReadFile(statePath(dir))
	var st State
	if err != nil || json.Unmarshal(raw, &st) != nil || st.Reason == "" {
		return State{}, false
	}
	return st, true
}

// WriteState publishes st for the service in dir.
func WriteState(dir string, st State) {
	_ = os.MkdirAll(filepath.Dir(statePath(dir)), 0o700)
	raw, _ := json.Marshal(st)
	tmp := statePath(dir) + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, statePath(dir))
	}
}

func clearState(dir string) { _ = os.Remove(statePath(dir)) }

// publish records what the service looks like after this reconcile: sick
// while its health fails, or while it crash loops (backoff held, a start that
// failed, or a restart that has not yet survived Window); healthy otherwise.
// The outage starts when it was first seen and lasts until the service is
// well again, across restarts.
func (s *Supervisor) publish(spec Spec, now time.Time) {
	s.mu.Lock()
	p := s.procs[spec.Name] // Start may have replaced the proc Reconcile saw
	if p == nil {
		s.mu.Unlock()
		return
	}
	var st State
	alive, next := p.alive(), p.bo.Next()
	switch {
	case spec.OwnerStopped():
	case alive && !p.failingSince.IsZero():
		st = State{Reason: ReasonHealth, Since: p.failingSince}
	case !next.IsZero() && now.Sub(p.started) < Window:
		// a restart that has not yet survived Window, alive or already dead
		// but not yet counted as an exit
		st = State{Reason: ReasonStart}
		if now.Before(next) {
			st.Next = next
		}
	case !alive && p.startFailed:
		st = State{Reason: ReasonStart}
		if now.Before(next) {
			st.Next = next
		}
	case !alive && !next.IsZero() && now.Before(next):
		st = State{Reason: ReasonStart, Next: next}
	}
	if st.Reason == "" {
		p.badSince = time.Time{}
		s.mu.Unlock()
		clearState(spec.Dir)
		return
	}
	if p.badSince.IsZero() || (!st.Since.IsZero() && st.Since.Before(p.badSince)) {
		p.badSince = st.Since
		if p.badSince.IsZero() {
			p.badSince = now
		}
	}
	st.Since = p.badSince
	s.mu.Unlock()
	WriteState(spec.Dir, st)
}

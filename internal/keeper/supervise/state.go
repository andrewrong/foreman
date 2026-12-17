package supervise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
)

// StateFileName is the record under <service dir>/run that exists only while
// the keeper sees the service as unavailable (D-326).
const StateFileName = "state.json"

// Reasons a service is unavailable.
const (
	ReasonHealth = "health"  // health check failing
	ReasonStart  = "start"   // the start fails
	ReasonGaveUp = "gave-up" // crashed more often than the cap allows; the keeper left it stopped (D-479)
)

// State is why a service is unavailable and since when.
type State struct {
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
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
func WriteState(dir string, st State) { writeJSONIfChanged(statePath(dir), st) }

func clearState(dir string) { _ = os.Remove(statePath(dir)) }

// publish records what the service looks like after this reconcile: sick
// while its health fails, a start failed, or the keeper gave up on it after
// crashes; healthy otherwise.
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
	gu, gaveUp := ReadGaveUp(spec.Dir)
	switch {
	case spec.OwnerStopped():
	case gaveUp:
		st = State{Reason: ReasonGaveUp, Since: gu.Since}
	case p.alive() && !p.failingSince.IsZero():
		st = State{Reason: ReasonHealth, Since: p.failingSince}
	case !p.alive() && p.startFailed:
		st = State{Reason: ReasonStart}
	}
	if st.Reason == "" {
		p.badSince = time.Time{}
		s.mu.Unlock()
		clearState(spec.Dir)
		for _, r := range []string{ReasonHealth, ReasonStart, ReasonGaveUp} {
			healthlog.Record(spec.Dir, r, healthlog.OK, "", now)
		}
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
	healthlog.Record(spec.Dir, st.Reason, healthlog.Bad, "", st.Since)
}

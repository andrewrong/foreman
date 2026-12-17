package supervise

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

// Health history (D-493): when a service's health went bad and when it came
// back, kept per service in run/health-history.jsonl for foreman web. It
// records transitions only, per source (the container watch, the check
// problems, the keeper's outage reasons), and is bounded in age and size.
const (
	HealthFileName  = "health-history.jsonl"
	HealthBad       = "bad"
	HealthOK        = "ok"
	HealthWindow    = 7 * 24 * time.Hour
	HealthMax       = 200
	HealthDetailMax = 200
)

// HealthEvent is one line of the history.
type HealthEvent struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	State  string    `json:"state"`
	Detail string    `json:"detail,omitempty"`
}

func healthPath(dir string) string { return filepath.Join(dir, "run", HealthFileName) }

// ReadHealth returns the recorded events, oldest first; unreadable lines are
// skipped.
func ReadHealth(dir string) []HealthEvent {
	raw, err := os.ReadFile(healthPath(dir))
	if err != nil {
		return nil
	}
	var out []HealthEvent
	for _, l := range bytes.Split(raw, []byte("\n")) {
		var e HealthEvent
		if json.Unmarshal(l, &e) == nil && e.Source != "" && !e.At.IsZero() {
			out = append(out, e)
		}
	}
	return out
}

// RecordHealth appends a transition of source to state at at, unless it is
// not one: a source already in that state, or recovering from nothing, adds
// nothing. Events older than HealthWindow before at are dropped, and only the
// newest HealthMax stay.
func RecordHealth(dir, source, state, detail string, at time.Time) {
	// The watch, the checks and the supervisor all write: serialise on a lock
	// file next to the history. Best effort; an unlockable dir falls through.
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o755); err == nil {
		lk := flock.New(filepath.Join(dir, "run", HealthFileName+".lock"))
		if lk.Lock() == nil {
			defer func() { _ = lk.Unlock() }()
		}
	}
	evs := ReadHealth(dir)
	last := HealthOK // a source with no history counts as well
	for _, e := range evs {
		if e.Source == source {
			last = e.State
		}
	}
	if last == state {
		return
	}
	if r := []rune(detail); len(r) > HealthDetailMax {
		detail = string(r[:HealthDetailMax]) + "…"
	}
	evs = append(evs, HealthEvent{At: at.UTC(), Source: source, State: state, Detail: detail})
	cut := 0
	for cut < len(evs)-1 && !evs[cut].At.After(at.Add(-HealthWindow)) {
		cut++
	}
	evs = evs[cut:]
	if len(evs) > HealthMax {
		evs = evs[len(evs)-HealthMax:]
	}
	var buf bytes.Buffer
	for _, e := range evs {
		b, _ := json.Marshal(e)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	p := healthPath(dir)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, buf.Bytes(), 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

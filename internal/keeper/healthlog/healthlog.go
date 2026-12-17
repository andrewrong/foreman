// Package healthlog is the keeper's per-service health history
// (run/health-history.jsonl, D-493): the one place that knows the line format,
// the bounds and the writer, shared by the keeper side (supervise, checks,
// dockerway) that records and by peek that reads. It imports no repo package.
package healthlog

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
	FileName  = "health-history.jsonl"
	Bad       = "bad"
	OK        = "ok"
	Window    = 7 * 24 * time.Hour
	Max       = 200
	DetailMax = 200
)

// Event is one line of the history.
type Event struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	State  string    `json:"state"`
	Detail string    `json:"detail,omitempty"`
}

func path(dir string) string { return filepath.Join(dir, "run", FileName) }

// Read returns the recorded events, oldest first; unreadable lines are
// skipped.
func Read(dir string) []Event {
	raw, err := os.ReadFile(path(dir))
	if err != nil {
		return nil
	}
	var out []Event
	for _, l := range bytes.Split(raw, []byte("\n")) {
		var e Event
		if json.Unmarshal(l, &e) == nil && e.Source != "" && !e.At.IsZero() {
			out = append(out, e)
		}
	}
	return out
}

// Record appends a transition of source to state at at, unless it is
// not one: a source already in that state, or recovering from nothing, adds
// nothing. Events older than Window before at are dropped, and only the
// newest Max stay.
func Record(dir, source, state, detail string, at time.Time) {
	// The watch, the checks and the supervisor all write: serialise on a lock
	// file next to the history. Best effort; an unlockable dir falls through.
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err == nil {
		lk := flock.New(filepath.Join(dir, "run", FileName+".lock"))
		if lk.Lock() == nil {
			defer func() { _ = lk.Unlock() }()
		}
	}
	evs := Read(dir)
	last := OK // a source with no history counts as well
	for _, e := range evs {
		if e.Source == source {
			last = e.State
		}
	}
	if last == state {
		return
	}
	if r := []rune(detail); len(r) > DetailMax {
		detail = string(r[:DetailMax]) + "…"
	}
	evs = append(evs, Event{At: at.UTC(), Source: source, State: state, Detail: detail})
	cut := 0
	for cut < len(evs)-1 && !evs[cut].At.After(at.Add(-Window)) {
		cut++
	}
	evs = evs[cut:]
	if len(evs) > Max {
		evs = evs[len(evs)-Max:]
	}
	var buf bytes.Buffer
	for _, e := range evs {
		b, _ := json.Marshal(e)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	p := path(dir)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, buf.Bytes(), 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

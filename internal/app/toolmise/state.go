package toolmise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// state is what survives a daemon restart: when the last complete check ended
// and which tools keep failing.
type state struct {
	CheckedAt time.Time          `json:"checked_at"`
	Fails     map[string]failure `json:"fails,omitempty"`
}

// failure is the run of consecutive failures of one tool for one version
// ("" is a failure to learn the latest version at all).
type failure struct {
	Version string `json:"version"`
	Count   int    `json:"count"`
	Noted   bool   `json:"noted"` // the main window has its note
	Err     string `json:"err,omitempty"`
}

// loadState reads the state file; a missing or unreadable one is an empty state
// (the check is then simply due).
func loadState(path string) state {
	var s state
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &s) != nil {
			s = state{}
		}
	}
	if s.Fails == nil {
		s.Fails = map[string]failure{}
	}
	return s
}

// save writes the state file atomically.
func (s state) save(path string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".toolmise-*")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(f.Name())
		if werr != nil {
			return werr
		}
		return cerr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}

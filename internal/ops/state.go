package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// State is what a verify run leaves for the hook (verify.state).
type State struct {
	Pass   bool      `json:"pass"`
	Tree   string    `json:"tree"`
	Base   string    `json:"base,omitempty"`
	At     time.Time `json:"at"`
	Failed []string  `json:"failed,omitempty"`
}

// StateDir is where state and log live: the configured directory, else
// <git dir>/foreman-ops.
func (r Repo) StateDir(c Config) string {
	if c.StateDir != "" {
		return c.StateDir
	}
	return filepath.Join(r.GitDir, "foreman-ops")
}

// WriteState saves s as verify.state in dir.
func WriteState(dir string, s State) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "verify.state"), data, 0o644)
}

// ReadState loads verify.state; ok is false when there is none.
func ReadState(dir string) (s State, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, "verify.state"))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return State{}, false
	}
	return s, true
}

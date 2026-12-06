// Package ship is the Go port of the ship script (D-267): merge task branches
// into the dev branch, gate them, wait for CI and push. This file holds the run
// record and the single-instance lock.
package ship

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/andrewrong/foreman/internal/clock"
)

// Record is the machine-readable outcome of one ship run.
type Record struct {
	ID        string    `json:"id"`
	Started   time.Time `json:"started"`
	Ended     time.Time `json:"ended,omitzero"`
	Branches  []string  `json:"branches,omitempty"`
	Base      string    `json:"base,omitempty"`
	Phase     string    `json:"phase"`
	Exit      int       `json:"exit"`
	Conflicts []string  `json:"conflicts,omitempty"`
	Dropped   []string  `json:"dropped,omitempty"` // branches the red check removed from this run
	Pushed    string    `json:"pushed,omitempty"`
	Flaky     []string  `json:"flaky,omitempty"`
	Message   string    `json:"message,omitempty"`
}

// Recorder writes records into a directory.
type Recorder struct {
	dir string
	clk clock.Clock
}

// NewRecorder returns a Recorder for dir.
func NewRecorder(dir string, clk clock.Clock) *Recorder { return &Recorder{dir: dir, clk: clk} }

const latestFile = "latest"

// Save writes <ID>.json and points latest at it, both through a temp file and
// rename so a crash never leaves a torn record.
func (r *Recorder) Save(rec Record) error {
	if rec.ID == "" || strings.ContainsAny(rec.ID, "/\\") {
		return fmt.Errorf("ship record: bad id %q", rec.ID)
	}
	if rec.Started.IsZero() {
		rec.Started = r.clk.Now()
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWrite(filepath.Join(r.dir, rec.ID+".json"), b); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(r.dir, latestFile), []byte(rec.ID+"\n"))
}

func atomicWrite(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return errors.Join(werr, cerr)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Latest reads the record the latest pointer names.
func Latest(dir string) (Record, error) {
	id, err := os.ReadFile(filepath.Join(dir, latestFile))
	if err != nil {
		return Record{}, err
	}
	return readRecord(filepath.Join(dir, strings.TrimSpace(string(id))+".json"))
}

func readRecord(path string) (Record, error) {
	var rec Record
	b, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	return rec, json.Unmarshal(b, &rec)
}

// Prune removes records started more than maxAge before now, never the one
// latest points at.
func Prune(dir string, now time.Time, maxAge time.Duration) error {
	keep, _ := os.ReadFile(filepath.Join(dir, latestFile))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.TrimSuffix(name, ".json") == strings.TrimSpace(string(keep)) {
			continue
		}
		rec, err := readRecord(filepath.Join(dir, name))
		if err != nil || now.Sub(rec.Started) <= maxAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// ErrLocked means another ship holds the lock.
var ErrLocked = errors.New("another ship is running")

// Lock takes the exclusive ship lock without blocking; the returned func
// releases it. The kernel drops it if the process dies.
func Lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	l := flock.New(path)
	ok, err := l.TryLock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrLocked
	}
	return func() { _ = l.Unlock() }, nil
}

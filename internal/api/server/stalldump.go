package server

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"time"
)

// Bounds of the stall dumps (D-587): the newest StallDumpKeep files stay, and
// one file is cut at StallDumpMaxBytes.
const (
	StallDumpKeep     = 5
	StallDumpMaxBytes = 4 << 20
)

const stallDumpPrefix = "goroutines-"

// stallDumper writes the goroutine stacks of the daemon once per stall: the
// first /health that reports a stuck scheduler loop, before keeper restarts the
// daemon and the evidence is gone. It re-arms when a /health says the loop is
// moving again (D-587).
type stallDumper struct {
	mu    sync.Mutex
	taken bool
}

// observe is called with every /health answer.
func (d *stallDumper) observe(s Source, in HealthInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !in.Stalled {
		d.taken = false
		return
	}
	if d.taken {
		return
	}
	d.taken = true
	path, err := writeStallDump(filepath.Join(s.Home, "logs", "stall-dumps"), s.Clock.Now(), in.Reason)
	if s.Logf == nil {
		return
	}
	if err != nil {
		s.Logf("stall dump failed: %v", err)
		return
	}
	s.Logf("scheduler loop stalled (%s); goroutine stacks saved to %s", in.Reason, path)
}

// writeStallDump writes all goroutine stacks (debug=2) to dir and prunes the
// older dumps beyond StallDumpKeep. File names sort by time.
func writeStallDump(dir string, now time.Time, reason string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var stacks bytes.Buffer
	if p := pprof.Lookup("goroutine"); p != nil {
		if err := p.WriteTo(&stacks, 2); err != nil {
			return "", err
		}
	}
	head := fmt.Sprintf("# foremand stall dump at %s\n# %s\n\n", now.UTC().Format(time.RFC3339), reason)
	path := filepath.Join(dir, stallDumpPrefix+now.UTC().Format("20060102T150405Z")+".txt")
	if err := os.WriteFile(path, capDump(append([]byte(head), stacks.Bytes()...)), 0o600); err != nil {
		return "", err
	}
	return path, pruneStallDumps(dir)
}

// capDump cuts a dump that exceeds StallDumpMaxBytes and says so.
func capDump(b []byte) []byte {
	if len(b) <= StallDumpMaxBytes {
		return b
	}
	return append(b[:StallDumpMaxBytes:StallDumpMaxBytes], "\n# cut at the size limit\n"...)
}

func pruneStallDumps(dir string) error {
	es, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range es {
		if strings.HasPrefix(e.Name(), stallDumpPrefix) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > StallDumpKeep {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return err
		}
		names = names[1:]
	}
	return nil
}

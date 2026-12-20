package failure

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/procid"
)

// VolumeEvidence saves what is known the moment the volume is found denied
// (D-542 2) into a directory that stays writable when the volume is not: the
// time, the failing path and operation, the foreman processes with their
// executable and whether that file still exists, and the macOS log of tccd and
// sandboxd around the moment. Everything is bounded (size, time, files kept)
// and nothing it does can fail the caller.
type VolumeEvidence struct {
	Dir         string
	Keep        int           // files kept; default 10
	MaxLogBytes int           // tail of the log kept; default 64 KiB
	Limit       time.Duration // time allowed for the log command; default 60s
	Procs       func() ([]procid.Proc, error)
	Exists      func(path string) bool
	Run         func(ctx context.Context, name string, args ...string) ([]byte, error)
	Clock       clock.Clock
	Logf        func(format string, args ...any)
}

// Collect writes one evidence file and prunes old ones. Errors are logged only.
func (e *VolumeEvidence) Collect(ctx context.Context, l Loss) {
	if err := e.collect(ctx, l); err != nil && e.Logf != nil {
		e.Logf("volume evidence not saved: %v", err)
	}
}

func (e *VolumeEvidence) collect(ctx context.Context, l Loss) error {
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "time: %s\npath: %s\noperation: %s\n", l.At.UTC().Format(time.RFC3339), l.Path, l.Op)
	for _, s := range l.Errs {
		fmt.Fprintf(&b, "probe error: %s\n", s)
	}
	b.WriteString("\nforeman processes:\n")
	procs := e.Procs
	if procs == nil {
		procs = procid.Executables
	}
	ps, err := procs()
	if err != nil {
		fmt.Fprintf(&b, "  (process list failed: %v)\n", err)
	}
	for _, p := range ps {
		if !strings.Contains(p.Exe, "foreman") {
			continue
		}
		state := "executable file exists"
		if !e.exists(p.Exe) {
			state = "executable file MISSING"
		}
		fmt.Fprintf(&b, "  pid %d %s (%s)\n", p.Pid, p.Exe, state)
	}
	b.WriteString("\nlog excerpt (tccd, sandboxd, last 5m):\n")
	b.Write(e.logTail(ctx))
	name := filepath.Join(e.Dir, "volume-loss-"+l.At.UTC().Format("20060102T150405Z")+".txt")
	if err := os.WriteFile(name, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return e.prune()
}

func (e *VolumeEvidence) exists(p string) bool {
	if e.Exists != nil {
		return e.Exists(p)
	}
	_, err := os.Stat(p)
	return err == nil
}

// logTail runs the log command under its own time limit; partial output of a
// failed or cut-off run is still kept.
func (e *VolumeEvidence) logTail(ctx context.Context) []byte {
	limit := e.Limit
	if limit <= 0 {
		limit = time.Minute
	}
	c, cancel := clock.WithTimeout(ctx, e.Clock, limit)
	defer cancel()
	run := e.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			var out bytes.Buffer
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdout = &out
			err := cmd.Run()
			return out.Bytes(), err
		}
	}
	out, err := run(c, "log", "show", "--info", "--debug", "--last", "5m", "--style", "compact",
		"--predicate", `process == "tccd" OR process == "sandboxd"`)
	max := e.MaxLogBytes
	if max <= 0 {
		max = 64 << 10
	}
	if len(out) > max {
		out = out[len(out)-max:]
	}
	if err != nil {
		out = append(out, fmt.Sprintf("\n(log command: %v)\n", err)...)
	}
	return out
}

// prune keeps the newest Keep files (the names sort by time).
func (e *VolumeEvidence) prune() error {
	keep := e.Keep
	if keep <= 0 {
		keep = 10
	}
	files, err := filepath.Glob(filepath.Join(e.Dir, "volume-loss-*.txt"))
	if err != nil || len(files) <= keep {
		return err
	}
	sort.Strings(files)
	for _, f := range files[:len(files)-keep] {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

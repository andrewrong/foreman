// Package tailnet makes the tailnet exposure of a service match its
// services.toml (D-511): after a deploy it registers the service with the
// external tailnet-serve tool and brings the mapping up, and on every pass it
// brings back a mapping that went missing. The tool is the only thing it
// touches, through an injectable Runner; an entry the owner disabled is left
// alone, and a failure goes to the main window's note mailbox, never to the
// owner.
package tailnet

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const (
	// DefaultDriftEvery is the least time between two looks at one service
	// outside a deploy; DefaultNoteEvery the least time between two notes about
	// the same service.
	DefaultDriftEvery = 2 * time.Minute
	DefaultNoteEvery  = time.Hour

	toolTimeout = 30 * time.Second
)

// Runner runs the tailnet-serve tool: it returns the combined output, and an
// error when the tool could not run or exited non-zero.
type Runner interface {
	Run(ctx context.Context, tool string, args ...string) (string, error)
}

// ExecRunner runs the tool through os/exec.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, tool string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout) // real-clock: bounds a child process
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// Reconciler keeps the tailnet mapping of every service that turns it on. Poll
// is called from the keeper loop only.
type Reconciler struct {
	Clock clock.Clock
	Run   Runner
	// Note leaves a note for the main window; Log records a line in keeper's log.
	Note func(text string)
	Log  func(text string)
	// DriftEvery and NoteEvery default to DefaultDriftEvery and DefaultNoteEvery.
	DriftEvery, NoteEvery time.Duration

	good     map[string]string    // service -> run/good it was last reconciled at
	looked   map[string]time.Time // service -> last look
	noted    map[string]time.Time // service -> last failure note
	disabled map[string]bool      // services whose disabled entry was already logged
}

// Poll looks at every service that turns tailnet on: at once when its run/good
// changed (a deploy settled, or keeper just started), otherwise at most once per
// DriftEvery.
func (r *Reconciler) Poll(ctx context.Context, all []*services.Service) {
	if r.good == nil {
		r.good, r.looked, r.noted, r.disabled = map[string]string{}, map[string]time.Time{}, map[string]time.Time{}, map[string]bool{}
	}
	every := cmpDur(r.DriftEvery, DefaultDriftEvery)
	now := r.Clock.Now()
	for _, s := range all {
		if !s.Tailnet.On {
			continue
		}
		g := readTrim(filepath.Join(s.Dir, "run", "good"))
		last, seen := r.looked[s.Name]
		if g == r.good[s.Name] && seen && now.Sub(last) < every {
			continue
		}
		r.good[s.Name], r.looked[s.Name] = g, now
		if err := r.reconcile(ctx, s); err != nil {
			r.fail(s, now, err)
		}
	}
}

// reconcile makes the registry and the mapping of s match its config.
func (r *Reconciler) reconcile(ctx context.Context, s *services.Service) error {
	t := s.Tailnet
	out, err := r.run(ctx, t.Tool, "status")
	if err != nil {
		return err
	}
	state := stateOf(out, s.Name)
	if state != "OFF" {
		delete(r.disabled, s.Name)
	}
	switch state {
	case "ON":
		return nil
	case "OFF": // the owner disabled it: keeper does not overrule that
		if !r.disabled[s.Name] {
			r.disabled[s.Name] = true
			r.log("tailnet: service %s is disabled in the tailnet-serve registry; keeper leaves it alone", s.Name)
		}
		return nil
	case "":
		if _, err := r.run(ctx, t.Tool, "register", s.Name, "--port", strconv.Itoa(t.Port), "--proto", t.Proto); err != nil {
			return err
		}
	}
	_, err = r.run(ctx, t.Tool, "up", s.Name)
	return err
}

// run runs one verb; the error names the command and what the tool printed.
func (r *Reconciler) run(ctx context.Context, tool string, args ...string) (string, error) {
	out, err := r.Run.Run(ctx, tool, args...)
	if err != nil {
		return out, &toolError{cmd: strings.Join(append([]string{tool}, args...), " "), out: strings.TrimSpace(out), err: err}
	}
	return out, nil
}

type toolError struct {
	cmd, out string
	err      error
}

func (e *toolError) Error() string {
	if e.out == "" {
		return fmt.Sprintf("%s: %v", e.cmd, e.err)
	}
	return fmt.Sprintf("%s: %v: %s", e.cmd, e.err, e.out)
}
func (e *toolError) Unwrap() error { return e.err }

// fail tells the main window, at most once per NoteEvery for one service.
func (r *Reconciler) fail(s *services.Service, now time.Time, err error) {
	if at, ok := r.noted[s.Name]; ok && now.Sub(at) < cmpDur(r.NoteEvery, DefaultNoteEvery) {
		return
	}
	r.noted[s.Name] = now
	if r.Note != nil {
		r.Note(fmt.Sprintf("keeper：服务 %s 的 tailnet 暴露没有对上 services.toml：%v（keeper 会继续重试，这条留言最多每小时一次）", s.Name, err))
	}
}

func (r *Reconciler) log(format string, a ...any) {
	if r.Log != nil {
		r.Log(fmt.Sprintf(format, a...))
	}
}

// stateOf is the STATE column of the row of name in `tailnet-serve status`
// (ON, OFF, MISSING, ...), "" when the registry has no such entry.
func stateOf(status, name string) string {
	for _, line := range strings.Split(status, "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[1] == name && f[0] != "UNMANAGED" {
			return f[0]
		}
	}
	return ""
}

func readTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

func cmpDur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

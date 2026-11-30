package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// DrainMax is how long keeper lets foremand drain before it gives up a
// self-deploy (keeper.yaml deploy.drain.max, D-139).
const DrainMax = 2 * time.Hour

var errDrainTimeout = errors.New("drain deadline passed")

// Drain is the marker <home>/keeper/drain.json: keeper wants to switch
// Service to SHA and asks foremand to start no new session until then. It
// counts only before Deadline, so a crashed keeper cannot stop dispatch for
// good. foremand reads it through Draining; the foreman binary shows it in
// `foreman status`.
type Drain struct {
	Service  string    `json:"service"`
	SHA      string    `json:"sha"`
	Deadline time.Time `json:"deadline"`
}

// Active reports whether the marker still holds at now.
func (d Drain) Active(now time.Time) bool { return now.Before(d.Deadline) }

// DrainPath is where the marker lives.
func DrainPath(home string) string { return filepath.Join(home, "keeper", "drain.json") }

// WriteDrain writes the marker atomically (temp file, rename).
func WriteDrain(home string, d Drain) error {
	dir := filepath.Dir(DrainPath(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".drain-*")
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(d)
	_, werr := f.Write(raw)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return werr
	}
	return os.Rename(f.Name(), DrainPath(home))
}

// ClearDrain removes the marker; a missing one is fine.
func ClearDrain(home string) { _ = os.Remove(DrainPath(home)) }

// ReadDrain returns the marker; ok is false when there is none or it cannot
// be read (an unreadable marker drains nothing).
func ReadDrain(home string) (d Drain, ok bool) {
	raw, err := os.ReadFile(DrainPath(home))
	if err != nil || json.Unmarshal(raw, &d) != nil {
		return Drain{}, false
	}
	return d, true
}

// Draining is the drain half of sched.Deps.Halted: true while an unexpired
// marker exists.
func Draining(home string, clk clock.Clock) func() bool {
	return func() bool {
		d, ok := ReadDrain(home)
		return ok && d.Active(clk.Now())
	}
}

// DrainStatus is the text of `foreman status` that says why nothing is being
// dispatched; "" when no drain is active.
func DrainStatus(home string, now time.Time) string {
	d, ok := ReadDrain(home)
	if !ok || !d.Active(now) {
		return ""
	}
	return fmt.Sprintf("\n部署排空中：不派发新会话，等 %s 切换到 %s（运行中的会话继续；最迟 %s 放弃）\n",
		d.Service, short(d.SHA), d.Deadline.Local().Format("01-02 15:04"))
}

// idleBefore waits for no running sessions before a step that needs it. A
// service that drains does not wait here: its checkout, build and selfcheck
// run while sessions go on, and only the switch waits (finalWait).
func (d *Deployer) idleBefore(ctx context.Context, s *services.Service) error {
	if d.Drain[s.Name] {
		return nil
	}
	return d.waitIdle(ctx, s)
}

// finalWait waits for idle right before the switch. A draining service first
// writes the marker, then waits up to DrainMax; the caller clears the marker.
func (d *Deployer) finalWait(ctx context.Context, s *services.Service, sha string) error {
	if !d.Drain[s.Name] {
		return d.waitIdle(ctx, s)
	}
	dl := d.Clock.Now().Add(DrainMax)
	if err := WriteDrain(d.Home, Drain{Service: s.Name, SHA: sha, Deadline: dl}); err != nil {
		return err
	}
	for {
		busy, err := d.busy(ctx, s)
		if err != nil || !busy {
			return err
		}
		if !d.Clock.Now().Before(dl) {
			return errDrainTimeout
		}
		if err := d.wait(ctx, BusyEvery); err != nil {
			return err
		}
	}
}

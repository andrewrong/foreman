package volume

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Volume loss (D-542): macOS can suddenly deny foreman the external volume that
// holds its home and the projects (a TCC refusal, surfacing as EPERM). Every
// session and check on that disk then fails at once, through no fault of the
// requirement. Monitor is the one place that decides whether that happened,
// holds dispatch while it lasts and lets it resume by itself. It never changes
// permissions, restarts anything or sends to the owner.
const (
	volumeEvery  = 30 * time.Second // probe interval while the loop ticks
	volumeGiveUp = 15 * time.Minute // a loss that lasts this long becomes a main-window note
	volumeStable = 2                // good probes in a row that end a loss
)

// Loss is what is known when the volume was found denied.
type Loss struct {
	At       time.Time
	Path, Op string
	Errs     []string
}

// Monitor watches the paths foreman works on (its home and every project).
type Monitor struct {
	Paths func() []string
	// Probe reads one path from the foreman process itself, outside any session
	// sandbox; nil means open and read one entry (DirProbe).
	Probe func(path string) error
	Clock clock.Clock
	// Evidence is asked once per loss to save what is known; it runs in the
	// background and its failure is its own business (D-542 2).
	Evidence func(context.Context, Loss)
	// Note leaves one line for the main window when a loss is not healing.
	Note func(context.Context, string) error
	Logf func(format string, args ...any)
	// Every and GiveUp override the defaults (tests).
	Every, GiveUp time.Duration

	mu       sync.Mutex
	lost     bool
	since    time.Time
	lossPath string
	lastTick time.Time
	good     int
	noted    bool
	noting   bool
	wg       sync.WaitGroup
}

// DirProbe is the default probe: stat can succeed on a directory that
// cannot be read, so it opens the path and reads one entry (a file is only
// opened).
func DirProbe(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
	return nil
}

// Held says that dispatch must not start new work (D-542 3); queued work
// stays as it is.
func (v *Monitor) Held() bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.lost
}

// Wait returns once the evidence collection started so far has finished.
func (v *Monitor) Wait() { v.wg.Wait() }

// Confirm is told that an operation on path failed with a refusal inside a
// session. It probes path and every watched path from this process; only an
// EPERM here is volume loss. The same text from inside the sandbox while this
// process reads everything is an ordinary sandbox refusal (D-542 1).
func (v *Monitor) Confirm(ctx context.Context, path, op string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lost {
		return true
	}
	return v.probeLocked(ctx, append([]string{path}, v.paths()...), op)
}

// Tick runs on the daemon loop: it probes at most every Every, finds a loss
// that no session reported, ends a loss after volumeStable good probes in a
// row and leaves the one note when it does not heal.
func (v *Monitor) Tick(ctx context.Context) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.Clock.Now()
	if !v.lastTick.IsZero() && now.Sub(v.lastTick) < v.every() {
		return
	}
	v.lastTick = now
	if !v.lost {
		v.probeLocked(ctx, v.paths(), "read")
		return
	}
	if bad := v.denied(v.paths()); bad.Path != "" {
		v.good = 0
	} else if v.good++; v.good >= volumeStable {
		v.logf("volume access is back after %s: dispatch resumes", now.Sub(v.since).Round(time.Second))
		v.lost, v.good, v.noted = false, 0, false
		return
	}
	if !v.noted && !v.noting && now.Sub(v.since) >= v.giveUp() && v.Note != nil {
		v.noting = true
		text := fmt.Sprintf("外接卷访问被系统拒绝已超过 %s 仍未恢复（%s）。foreman 不会改动权限、点弹窗或重启服务；"+
			"可能需要 owner 处理（授权后或需 restart 受影响的进程）。证据已存到证据目录。",
			v.giveUp(), v.lossPath)
		v.wg.Add(1)
		go v.leaveNote(ctx, text, v.since)
	}
}

// leaveNote writes the note off the loop (a denied work.db must not stall it)
// and keeps the wish until a write succeeds: the next probe interval retries.
func (v *Monitor) leaveNote(ctx context.Context, text string, episode time.Time) {
	defer v.wg.Done()
	err := v.Note(ctx, text)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.noting = false
	if err != nil {
		v.logf("main-window note not saved, will retry: %v", err)
		return
	}
	if v.lost && v.since.Equal(episode) {
		v.noted = true
	}
}

// probeLocked declares a loss when one of paths is denied; callers hold mu.
func (v *Monitor) probeLocked(ctx context.Context, paths []string, op string) bool {
	l := v.denied(paths)
	if l.Path == "" {
		return false
	}
	l.At, l.Op = v.Clock.Now(), op
	v.lost, v.since, v.lossPath, v.good, v.noted = true, l.At, l.Path, 0, false
	v.logf("volume access denied at %s (%s): dispatch is held, evidence is saved, probing for recovery", l.Path, op)
	if v.Evidence != nil {
		v.wg.Add(1)
		go func() {
			defer v.wg.Done()
			v.Evidence(ctx, l)
		}()
	}
	return true
}

// denied probes paths in order and returns the first EPERM, with every
// refusal seen; only EPERM counts (ENOENT or a mode bit is not a TCC denial).
func (v *Monitor) denied(paths []string) Loss {
	probe := v.Probe
	if probe == nil {
		probe = DirProbe
	}
	var l Loss
	for _, p := range paths {
		if p == "" {
			continue
		}
		if err := probe(p); errors.Is(err, syscall.EPERM) {
			if l.Path == "" {
				l.Path = p
			}
			l.Errs = append(l.Errs, err.Error())
		}
	}
	return l
}

func (v *Monitor) paths() []string {
	if v.Paths == nil {
		return nil
	}
	return v.Paths()
}

func (v *Monitor) logf(format string, args ...any) {
	if v.Logf != nil {
		v.Logf(format, args...)
	}
}

func (v *Monitor) every() time.Duration {
	if v.Every > 0 {
		return v.Every
	}
	return volumeEvery
}

func (v *Monitor) giveUp() time.Duration {
	if v.GiveUp > 0 {
		return v.GiveUp
	}
	return volumeGiveUp
}

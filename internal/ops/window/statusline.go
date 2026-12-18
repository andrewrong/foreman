package window

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/harness/claude"
)

// statusForwardEvery is how long an unchanged reading is held back before the
// statusLine forwards it again (D-521): claude renders the line far more often
// than the quota moves.
const statusForwardEvery = time.Minute

// statusForwardTimeout bounds the forward so a stuck daemon never stalls the
// TUI; the line is printed before the forward starts.
const statusForwardTimeout = time.Second

// StatusLine is the command claude runs to draw a window's status line (D-521).
// It prints the rate-limit windows it was given and forwards them to the
// daemon, which merges them into the model quota. It never fails: the line is
// decoration, and a window must not be disturbed by a daemon that is down.
type StatusLine struct {
	Clock   clock.Clock
	Window  string // window id; names the throttle file
	TmpDir  string // the window's own temp dir (the foreman home is read-only in the sandbox)
	Forward func(ctx context.Context, ws []claude.StatusWindow) error
}

// Run reads claude's statusLine JSON from in and writes the line to out.
func (s StatusLine) Run(in io.Reader, out io.Writer) {
	raw, _ := io.ReadAll(io.LimitReader(in, 1<<20))
	ws := claude.ParseStatusLine(raw)
	parts := make([]string, 0, len(ws))
	for _, w := range ws {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Window, w.UsedPct))
	}
	fmt.Fprintln(out, strings.Join(parts, " | "))
	if len(ws) == 0 || s.Forward == nil || !s.due(ws) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), statusForwardTimeout) // real-clock: bounds a stuck daemon so the TUI never waits
	defer cancel()
	if s.Forward(ctx, ws) == nil {
		s.remember(ws)
	}
}

type statusMemo struct {
	At   int64  `json:"at"` // unix seconds of the last forward
	Seen string `json:"seen"`
}

func (s StatusLine) file() string {
	return filepath.Join(s.TmpDir, "foreman-quota-"+filepath.Base(s.Window)+".json")
}

func statusKey(ws []claude.StatusWindow) string {
	var b strings.Builder
	for _, w := range ws {
		fmt.Fprintf(&b, "%s=%.1f@%d;", w.Window, w.UsedPct, w.ResetsAt)
	}
	return b.String()
}

// due tells whether to forward: the values changed or the last forward is
// 60s old. The file is read without a lock; a race only costs one extra or
// one late forward, and the daemon merge does not care.
func (s StatusLine) due(ws []claude.StatusWindow) bool {
	var m statusMemo
	b, err := os.ReadFile(s.file())
	if err != nil || json.Unmarshal(b, &m) != nil {
		return true
	}
	return m.Seen != statusKey(ws) || s.Clock.Now().Unix()-m.At >= int64(statusForwardEvery/time.Second)
}

func (s StatusLine) remember(ws []claude.StatusWindow) {
	b, err := json.Marshal(statusMemo{At: s.Clock.Now().Unix(), Seen: statusKey(ws)})
	if err != nil {
		return
	}
	tmp := s.file() + fmt.Sprintf(".%d", os.Getpid())
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.file())
	}
}

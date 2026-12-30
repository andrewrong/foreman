package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// LogsDir is FOREMAN_HOME/logs (D-108): denyRead + denyWrite for sandboxes.
func LogsDir(home string) string { return filepath.Join(home, "logs") }

// LogFile is the structured log of foremand: one JSON object per line.
func LogFile(home string) string { return filepath.Join(LogsDir(home), "foremand.jsonl") }

// Rotation limits of the log file (lumberjack): megabytes per file, number
// of rotated files kept, and days they are kept.
const (
	logMaxSizeMB  = 20
	logMaxBackups = 5
	logMaxAgeDays = 30
)

// NewLogger builds the daemon's logger (D-108): every record goes to
// logs/foremand.jsonl as JSON (rotated by size) and to out as a human-readable
// line. Record times come from clk. The returned closer closes the file.
func NewLogger(home string, out io.Writer, clk clock.Clock) (*slog.Logger, io.Closer, error) {
	if err := os.MkdirAll(LogsDir(home), 0o700); err != nil {
		return nil, nil, err
	}
	file := &lumberjack.Logger{Filename: LogFile(home), MaxSize: logMaxSizeMB, MaxBackups: logMaxBackups, MaxAge: logMaxAgeDays}
	h := slog.NewMultiHandler(slog.NewJSONHandler(file, nil), &lineHandler{w: out, mu: &sync.Mutex{}})
	return slog.New(clockHandler{Handler: h, clk: clk}), file, nil
}

// clockHandler stamps records with the injected clock.
type clockHandler struct {
	slog.Handler
	clk clock.Clock
}

func (c clockHandler) Handle(ctx context.Context, r slog.Record) error {
	r.Time = c.clk.Now()
	return c.Handler.Handle(ctx, r)
}

func (c clockHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return clockHandler{Handler: c.Handler.WithAttrs(a), clk: c.clk}
}

func (c clockHandler) WithGroup(name string) slog.Handler {
	return clockHandler{Handler: c.Handler.WithGroup(name), clk: c.clk}
}

// lineHandler writes the message as the human line, followed by the
// attributes as key=value: `s1 l1_pass -> done/merge reason  [req=r1 run=u2]`
// keeps the shape of the lines the daemon printed before D-108.
type lineHandler struct {
	w     io.Writer
	mu    *sync.Mutex // shared by the handlers WithAttrs derives
	attrs []slog.Attr
}

func (h *lineHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *lineHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	var kv []string
	add := func(a slog.Attr) bool {
		if a.Value.Kind() == slog.KindString && a.Value.String() == "" {
			return true
		}
		kv = append(kv, a.Key+"="+a.Value.String())
		return true
	}
	for _, a := range h.attrs {
		add(a)
	}
	r.Attrs(add)
	if len(kv) > 0 {
		fmt.Fprintf(&b, "  [%s]", strings.Join(kv, " "))
	}
	b.WriteByte('\n')
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.w, b.String())
	return err
}

func (h *lineHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return &lineHandler{w: h.w, mu: h.mu, attrs: append(append([]slog.Attr(nil), h.attrs...), a...)}
}

func (h *lineHandler) WithGroup(string) slog.Handler { return h }

// Say writes one daemon line at level: a record on l when there is one, else a
// plain line on out.
func Say(l *slog.Logger, out io.Writer, level slog.Level, msg string, attrs ...any) {
	if l != nil {
		l.Log(context.Background(), level, msg, attrs...)
		return
	}
	fmt.Fprintln(out, msg)
}

// Checks logs the startup checks; a failed one is a warning.
func Checks(ctx context.Context, log *slog.Logger, checks []recover.Check) {
	for _, c := range checks {
		level := slog.LevelInfo
		if !c.OK {
			level = slog.LevelWarn
		}
		log.Log(ctx, level, c.String(), "check", c.Name, "ok", c.OK)
	}
}

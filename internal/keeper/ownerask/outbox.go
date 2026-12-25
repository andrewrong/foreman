package ownerask

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Noticer sends plain text to the owner through foremand's notify path.
type Noticer interface {
	Notice(ctx context.Context, text string) error
}

// Outbox records every notice in notices.log and the output, and delivers it
// through the Owner (a Noticer). A notice the Owner cannot take (foremand down) waits in
// keeper/outbox and is retried by Flush, oldest first.
type Outbox struct {
	Home  string
	Out   io.Writer
	Clock clock.Clock
	Owner Noticer // nil: log only
}

func (o *Outbox) dir() string { return filepath.Join(o.Home, "keeper", "outbox") }

// Log writes msg to notices.log and the output only: nothing goes to the owner.
func (o *Outbox) Log(msg string) {
	line := o.Clock.Now().Format("2006-01-02 15:04:05 ") + msg + "\n"
	if o.Out != nil {
		_, _ = io.WriteString(o.Out, line)
	}
	_ = os.MkdirAll(filepath.Join(o.Home, "keeper"), 0o700)
	if f, err := os.OpenFile(filepath.Join(o.Home, "keeper", "notices.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = f.WriteString(line)
		f.Close()
	}
}

// Send logs msg and tries to deliver it now.
func (o *Outbox) Send(msg string) {
	o.Log(msg)
	if o.Owner == nil {
		return
	}
	ctx, cancel := clock.WithTimeout(context.Background(), o.Clock, 10*time.Second)
	defer cancel()
	if o.Owner.Notice(ctx, msg) == nil {
		return
	}
	if err := os.MkdirAll(o.dir(), 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(o.dir(), fmt.Sprintf("%020d.txt", o.Clock.Now().UnixNano())), []byte(msg), 0o600)
	}
}

// Flush retries the waiting notices; it stops at the first failure.
func (o *Outbox) Flush(ctx context.Context) {
	if o.Owner == nil {
		return
	}
	ents, _ := os.ReadDir(o.dir())
	for _, e := range ents {
		p := filepath.Join(o.dir(), e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if o.Owner.Notice(ctx, string(raw)) != nil {
			return
		}
		_ = os.Remove(p)
	}
}

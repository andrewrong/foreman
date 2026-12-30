package jobs

import (
	"sync"
	"time"

	"github.com/jonboulle/clockwork"

	"github.com/andrewrong/foreman/internal/clock"
)

// bridge gives gocron an injected clock (C-05). It has only what gocron calls:
// Now, NewTimer and AfterFunc. The daemon runs on gocron's own clock.
type bridge struct {
	clockwork.Clock // nil: gocron calls nothing else
	c               clock.Clock
}

func (b bridge) Now() time.Time { return b.c.Now() }

func (b bridge) NewTimer(d time.Duration) clockwork.Timer { return &timer{Timer: b.c.NewTimer(d)} }

func (b bridge) AfterFunc(d time.Duration, f func()) clockwork.Timer {
	t := &timer{Timer: b.c.NewTimer(d), stopped: make(chan struct{})}
	go func() {
		select {
		case <-t.C():
			f()
		case <-t.stopped:
		}
	}()
	return t
}

type timer struct {
	clock.Timer
	stopped chan struct{} // of an AfterFunc
	once    sync.Once
}

func (t *timer) Chan() <-chan time.Time { return t.C() }

func (t *timer) Stop() bool {
	if t.stopped != nil {
		t.once.Do(func() { close(t.stopped) })
	}
	return t.Timer.Stop()
}

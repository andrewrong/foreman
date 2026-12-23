package kit

import (
	"errors"
	"sync"

	"github.com/andrewrong/foreman/internal/app"
)

// FakeMainWindow stands in for the owner's main window in every e2e world: it
// records what foremand leaves in the mailbox and how often it wakes the window,
// and is open until a test closes it. Fixture.Config installs one, so no test
// can reach the real herdr or claude of the machine it runs on.
type FakeMainWindow struct {
	mu      sync.Mutex
	up      bool
	mailbox []string
	wakes   int
}

// SetUp opens or closes the window.
func (f *FakeMainWindow) SetUp(up bool) { f.mu.Lock(); f.up = up; f.mu.Unlock() }

// Seen is the notes left for the window and the wakes sent to it so far.
func (f *FakeMainWindow) Seen() (notes []string, wakes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mailbox...), f.wakes
}

// Window is the app.MainWindow backed by the fake.
func (f *FakeMainWindow) Window() *app.MainWindow {
	return &app.MainWindow{
		Running: func(id string) (bool, error) { f.mu.Lock(); defer f.mu.Unlock(); return id == "main" && f.up, nil },
		Note: func(id, text string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if id != "main" {
				return errors.New("not main")
			}
			f.mailbox = append(f.mailbox, text)
			return nil
		},
		Wake: func(id string) error { f.mu.Lock(); f.wakes++; f.mu.Unlock(); return nil },
	}
}

package shorttmp

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// The limits of the Go build cache of one requirement window (D-657).
const (
	// WindowGoCacheMaxBytes caps the go-build directory of each window.
	WindowGoCacheMaxBytes int64 = 5 << 30
	// goMtimeInterval is mtimeInterval of cmd/go/internal/cache: a use refreshes
	// an entry's mtime only when it is at least this old, so an mtime may be
	// that much older than the last use.
	goMtimeInterval = time.Hour
	// windowCacheMaxAge is the mtime age that proves two days without a use.
	windowCacheMaxAge = 48*time.Hour + goMtimeInterval
	// windowCacheKeep spares entries from the size trim. Longer than
	// goMtimeInterval: an entry used within the last hour never looks older.
	windowCacheKeep = 2 * goMtimeInterval
	windowCacheEach = time.Hour
)

// WindowGoCacheDir is the directory of the Go build cache in a window cache.
const WindowGoCacheDir = "go-build"

// WindowCacheRoot holds the cache directories of the requirement windows, one
// per window.
func WindowCacheRoot(userHome string) string {
	return filepath.Join(userHome, "Library", "Caches", "foreman-window")
}

// WindowCaches trims the Go build cache of every window, one pass an hour in
// the background: a walk of several large caches must not hold up the caller.
type WindowCaches struct {
	MaxBytes int64 // per window; 0 means WindowGoCacheMaxBytes

	mu     sync.Mutex
	next   time.Time
	busy   bool
	failed map[string]string // window to the error already logged
}

// Start runs a pass on wg when one is due and none is running. An empty
// userHome means there are no window caches to look after.
func (w *WindowCaches) Start(userHome string, now time.Time, wg *sync.WaitGroup, logf func(string)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if userHome == "" || w.busy || now.Before(w.next) {
		return
	}
	w.busy, w.next = true, now.Add(windowCacheEach)
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.pass(WindowCacheRoot(userHome), now, logf)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.busy = false
	}()
}

// pass trims each window on its own. Only real directories are entered, so no
// symlink leads it out of root.
func (w *WindowCaches) pass(root string, now time.Time, logf func(string)) {
	windows, err := os.ReadDir(root)
	w.report("", err, logf)
	for _, e := range windows {
		if e.IsDir() {
			w.report(e.Name(), w.trim(root, e.Name(), now, logf), logf)
		}
	}
}

func (w *WindowCaches) trim(root, window string, now time.Time, logf func(string)) error {
	dir := filepath.Join(root, window, WindowGoCacheDir)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return err
	}
	maxBytes := w.MaxBytes
	if maxBytes == 0 {
		maxBytes = WindowGoCacheMaxBytes
	}
	files, freed, left, err := trimLocked(dir, now, windowCacheMaxAge, maxBytes, windowCacheKeep)
	if files > 0 {
		logf(fmt.Sprintf("window go cache %s: removed %d files (%d bytes), %d bytes left", window, files, freed, left))
	}
	return err
}

// report logs the error of a window once, until it changes or goes away. A
// missing directory and a cache in use are not errors.
func (w *WindowCaches) report(window string, err error, logf func(string)) {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrGoCacheInUse) || errors.Is(err, syscall.ENOTDIR) {
		err = nil
	}
	if err == nil {
		delete(w.failed, window)
		return
	}
	if w.failed[window] == err.Error() {
		return
	}
	if w.failed == nil {
		w.failed = map[string]string{}
	}
	w.failed[window] = err.Error()
	logf(fmt.Sprintf("window go cache %s: %v", window, err))
}

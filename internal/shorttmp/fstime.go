package shorttmp

import (
	"os"
	"time"
)

// FSNow reads the file system's own idea of now: the mtime of a file made in
// root this instant.
func FSNow(root string) (time.Time, bool) {
	f, err := os.CreateTemp(root, ".probe-")
	if err != nil {
		return time.Time{}, false
	}
	defer os.Remove(f.Name())
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// FileTimeNow is now, held back to the file system's time: file times are
// wall-clock times, and a clock that runs ahead of them (a fake one) must not
// make a young file look old. ok is false when the file system's time cannot be
// read (a root the process may not write into, as under a sandbox): then the
// clock cannot be checked and callers must delete nothing by age (D-575).
func FileTimeNow(dir string, now time.Time) (time.Time, bool) {
	wall, ok := FSNow(dir)
	if !ok {
		return time.Time{}, false
	}
	if now.After(wall) {
		return wall, true
	}
	return now, true
}

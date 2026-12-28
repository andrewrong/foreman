package scripted

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// A scripted session is detached like a real one, but it must not outlive the
// test process that started it: held at a Block action it would stay for ever,
// with the CPU budget slots it inherited (D-604). The process that builds the
// invocation takes a shared lock on the script file and never drops it; the
// child waits for the exclusive lock, which the kernel grants when the holder
// is gone, however it ended. Nothing is created and nothing polls.

// holdScript locks the script for the life of this process. The descriptor is
// deliberately a raw one that nothing closes: an *os.File would be closed, and
// the lock dropped, when the garbage collector found it unused.
func holdScript(path string) error {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the child reports the missing script itself
	}
	if err != nil {
		return err
	}
	return flock(fd, syscall.LOCK_SH)
}

// endWithHost exits the child once no process holds the script at path.
func endWithHost(path string) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return // RunChild reports it
	}
	go func() {
		if flock(fd, syscall.LOCK_EX) == nil {
			os.Exit(1)
		}
	}()
}

func flock(fd, how int) error {
	for {
		if err := syscall.Flock(fd, how); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

package scripted

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestBlockEndsOnOneByte: a session held at a Block action goes on when one
// byte arrives on the FIFO, even while the writer is still open. Waiting for
// end of file instead made the release depend on the reader being awake when
// the writer opened and closed: macOS loses the reader's wakeup then, and the
// session stayed blocked in open(2) for ever.
func TestBlockEndsOnOneByte(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errw io.Writer = io.Discard, io.Discard
	c := &child{env: func(string) string { return "" }, out: out, errw: errw}
	done := make(chan error, 1)
	go func() {
		_, _, err := c.do(Action{Block: fifo})
		done <- err
	}()
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0) // returns once the child has the FIFO open
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close() // still open when the child must have gone on
	if _, err := w.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Block action: %v", err)
	}
}

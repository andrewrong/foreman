package ship

import (
	"io"
	"sync"
)

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// SyncWriter serializes writes to w. The CI wait and the slow gates report at
// the same time (D-330), so everything one ship prints must go through one
// shared SyncWriter.
func SyncWriter(w io.Writer) io.Writer { return &syncWriter{w: w} }

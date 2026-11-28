package kit

import (
	"bytes"
	"sync"
)

type SyncBuf struct {
	Mu sync.Mutex
	B  bytes.Buffer
}

func (s *SyncBuf) Write(p []byte) (int, error) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.B.Write(p)
}

func (s *SyncBuf) String() string {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.B.String()
}

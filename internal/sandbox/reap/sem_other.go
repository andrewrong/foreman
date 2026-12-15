//go:build !darwin && !linux

package reap

// RealSem has no SysV semaphore table on this platform.
func RealSem() SemTable { return noSem{} }

type noSem struct{}

func (noSem) List() ([]SemSet, error)  { return nil, nil }
func (noSem) PgRunning() (bool, error) { return false, nil }
func (noSem) Remove(int) error         { return nil }

//go:build !darwin && !linux

package launch

import "errors"

// RealShm has no SysV shared memory table on this platform.
func RealShm() ShmTable { return noShm{} }

type noShm struct{}

func (noShm) List() ([]ShmSeg, error) {
	return nil, errors.New("launch: SysV shared memory is not supported here")
}
func (noShm) Remove(int) error { return errors.New("launch: SysV shared memory is not supported here") }

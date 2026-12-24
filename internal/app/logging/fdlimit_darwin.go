package logging

import "golang.org/x/sys/unix"

// kernelFileLimit is kern.maxfilesperproc: setrlimit refuses a soft limit above
// it even when the hard limit is unlimited.
func kernelFileLimit() uint64 {
	n, err := unix.SysctlUint32("kern.maxfilesperproc")
	if err != nil {
		return 0
	}
	return uint64(n)
}

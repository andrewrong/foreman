//go:build !darwin

package logging

// kernelFileLimit: only darwin has a per-process cap below the hard limit.
func kernelFileLimit() uint64 { return 0 }

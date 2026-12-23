//go:build !unix

package shorttmp

import "io/fs"

// allocatedBytes falls back to the apparent size where block counts are not
// available (D-584).
func allocatedBytes(fi fs.FileInfo) int64 { return fi.Size() }

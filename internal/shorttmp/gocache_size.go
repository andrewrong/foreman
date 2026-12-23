//go:build unix

package shorttmp

import (
	"io/fs"
	"syscall"
)

// allocatedBytes is what the entry occupies on disk (blocks times 512, never
// less than its apparent size): a RAM disk allocates in blocks, so tens of
// thousands of small entries take more than their sizes add up to (D-584).
func allocatedBytes(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if b := int64(st.Blocks) * 512; b > fi.Size() {
			return b
		}
	}
	return fi.Size()
}

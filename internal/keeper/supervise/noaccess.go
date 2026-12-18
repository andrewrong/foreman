package supervise

import (
	"errors"
	"io/fs"
	"os"
)

// NoAccessText is what `foreman status` says of a service whose state files
// exist but cannot be read: a sandboxed window (D-530). Never "已停止" or
// "部署中", which would claim what was not seen.
const NoAccessText = "无法确认（沙盒内无权限读取）"

// Unreadable reports a file among paths that exists but cannot be opened for
// lack of permission. A file that is not there is not unreadable: that is how
// a stopped service looks.
func Unreadable(paths ...string) bool {
	for _, p := range paths {
		f, err := os.Open(p)
		if err == nil {
			f.Close()
		} else if errors.Is(err, fs.ErrPermission) {
			return true
		}
	}
	return false
}

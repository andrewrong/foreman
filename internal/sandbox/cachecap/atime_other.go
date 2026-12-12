//go:build !darwin && !linux

package cachecap

import (
	"os"
	"time"
)

func accessTime(fi os.FileInfo) time.Time { return fi.ModTime() }

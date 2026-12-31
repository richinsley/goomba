//go:build unix

package staging

import (
	"io/fs"
	"syscall"
)

// FileID returns the device and inode of a file.
func FileID(fi fs.FileInfo) (dev, ino uint64, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), true
}

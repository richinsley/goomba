//go:build !unix

package staging

import "io/fs"

func FileID(fs.FileInfo) (dev, ino uint64, ok bool) { return 0, 0, false }

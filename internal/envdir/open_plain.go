//go:build !windows && !(darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris)

package envdir

import "os"

// OpenNoFollow opens the directory dir; this platform offers no way to
// refuse a final symlink.
func OpenNoFollow(dir string) (*os.File, error) {
	return os.Open(dir)
}

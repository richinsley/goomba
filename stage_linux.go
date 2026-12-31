package goomba

import (
	"context"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

const haveExchange = true

// exchangeDirs swaps the directories at a and b in one step.
func exchangeDirs(a, b string) error {
	err := unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return fmt.Errorf("%w: this file system cannot exchange two directories: %w", errors.ErrUnsupported, err)
	}
	return err
}

// cloneTree makes dst, which must not exist, a copy of the directory src.
func cloneTree(ctx context.Context, src, dst string) error { return linkTree(ctx, src, dst) }

// syncTree writes everything on the file system that holds dir to disk.
func syncTree(dir *os.File) error { return unix.Syncfs(int(dir.Fd())) }

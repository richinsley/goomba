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
	err := unix.RenamexNp(a, b, unix.RENAME_SWAP)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return fmt.Errorf("%w: this file system cannot exchange two directories: %w", errors.ErrUnsupported, err)
	}
	return err
}

// cloneTree makes dst, which must not exist, a copy of the directory src: a
// clone of the whole tree, which shares its data until either side is
// written, or hard links where the file system cannot clone.
func cloneTree(ctx context.Context, src, dst string) error {
	err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if errors.Is(err, unix.ENOTSUP) {
		return linkTree(ctx, src, dst)
	}
	return err
}

// syncTree asks for everything written so far to be put on disk. macOS
// starts that without waiting for the drive.
func syncTree(*os.File) error { return unix.Sync() }

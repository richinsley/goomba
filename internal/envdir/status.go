package envdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/richinsley/goomba/internal/safedir"
)

// CheckComplete is goomba.CheckComplete, which describes it, for a prefix
// that is not empty. beforeLock, if set, runs between the first reading and
// the locked one (tests use it to change the prefix there).
func CheckComplete(prefix string, beforeLock func()) error {
	resolved, err := safedir.ResolvePath(prefix)
	if err != nil {
		return WrapError(prefix, err)
	}
	fail := func(err error) error { return fmt.Errorf("goomba: prefix %s: %w", resolved, err) }
	d, _, err := OpenDir(resolved)
	if err != nil {
		return err
	}
	defer Unlock(d)
	st, err := ReadState(d)
	if err != nil {
		return fail(err)
	}
	if st.entries == 0 {
		return fail(st.Verdict())
	}
	if beforeLock != nil {
		beforeLock()
	}
	if err := TryLockShared(d); err != nil {
		return fail(err)
	}
	if st, err = ReadState(d); err != nil {
		return fail(err)
	}
	if err := st.Verdict(); err != nil {
		return fail(err)
	}
	return nil
}

// OpenDir opens the resolved prefix directory, without following a
// symlink there and without locking it, and checks that it is a directory
// of the user's own (safedir.CheckOwnDir). Errors are wrapped for the
// caller to return.
func OpenDir(resolved string) (*os.File, os.FileInfo, error) {
	fail := func(err error) error { return fmt.Errorf("goomba: prefix %s: %w", resolved, err) }
	d, err := OpenNoFollow(resolved)
	if err != nil {
		return nil, nil, fail(err)
	}
	fi, err := d.Stat()
	switch {
	case err != nil:
		err = fail(err)
	case !fi.IsDir():
		err = fail(ErrNotADir)
	default:
		if err = safedir.CheckOwnDir(resolved, fi); err != nil {
			err = WrapError(resolved, err)
		}
	}
	if err != nil {
		Unlock(d)
		return nil, nil, err
	}
	return d, fi, nil
}

// RemoveIncomplete is goomba.RemoveIncomplete, which describes it, for a
// prefix that is not empty.
func RemoveIncomplete(prefix string) error {
	if !HaveLock {
		return fmt.Errorf("goomba: remove interrupted prefix %s: %w: no prefix lock on this platform", prefix, errors.ErrUnsupported)
	}
	abs, err := filepath.Abs(prefix)
	if err != nil {
		return fmt.Errorf("goomba: prefix %s: %w", prefix, err)
	}
	resolved, err := safedir.ResolvePath(prefix)
	if err != nil {
		return WrapError(prefix, err)
	}
	return remove(resolved, resolved != abs, false)
}

// RemoveEnvironment is goomba.RemoveEnvironment, which describes it, for a
// prefix that is not empty.
func RemoveEnvironment(prefix string) error {
	if !HaveLock {
		return fmt.Errorf("goomba: remove environment %s: %w: no prefix lock on this platform", prefix, errors.ErrUnsupported)
	}
	abs, err := filepath.Abs(prefix)
	if err != nil {
		return fmt.Errorf("goomba: prefix %s: %w", prefix, err)
	}
	resolved, err := safedir.ResolvePath(prefix)
	if err != nil {
		return WrapError(prefix, err)
	}
	return remove(resolved, resolved != abs, true)
}

// remove is RemoveIncomplete for the resolved prefix path; with
// keepDir set it leaves the emptied prefix directory in place.
func remove(resolved string, keepDir, finished bool) error {
	fail := func(err error) error { return fmt.Errorf("goomba: prefix %s: %w", resolved, err) }
	d, fi, err := OpenDir(resolved)
	if err != nil {
		return err
	}
	defer Unlock(d)
	st, err := ReadState(d)
	if err != nil {
		return fail(err)
	}
	if finished {
		if v := st.Verdict(); v != nil && !errors.Is(v, ErrIncomplete) {
			return fail(fmt.Errorf("not removed: %w", v))
		}
	} else if st.entries == 0 {
		return fail(fmt.Errorf("not removed: %w: %w", ErrNotIncomplete, st.Verdict()))
	}
	if err := LockOpen(d); err != nil {
		return fail(err)
	}
	if now, err := os.Lstat(resolved); errors.Is(err, fs.ErrNotExist) {
		// Another RemoveIncomplete removed it meanwhile.
		return fail(fmt.Errorf("removed by another process while it was being locked: %w", err))
	} else if err != nil || !os.SameFile(now, fi) {
		return fail(errors.New("prefix was replaced while it was being locked"))
	}
	if st, err = ReadState(d); err != nil {
		return fail(err)
	}
	if finished {
		if v := st.Verdict(); v != nil {
			return fail(fmt.Errorf("not removed: %w", v))
		}
	} else if !st.interrupted() {
		if v := st.Verdict(); v != nil {
			return fail(fmt.Errorf("not removed: %w: %w", ErrNotIncomplete, v))
		}
		return fail(fmt.Errorf("not removed: %w: it holds a finished environment", ErrNotIncomplete))
	}
	for range 3 {
		if err := Empty(d); err != nil {
			return fail(err) // the marker stays
		}
		if keepDir {
			return nil
		}
		switch err = rmdirSame(resolved, fi); {
		case err == nil:
			return nil
		case isBusy(err):
			return nil // the prefix is a mount point: emptied, kept
		case !isNotEmpty(err):
			return fail(err)
		}
		// Something appeared since it was emptied: empty it again.
	}
	_ = markIncomplete(d)
	return fail(err)
}

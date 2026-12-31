package goomba

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/richinsley/goomba/internal/envdir"
	"github.com/richinsley/goomba/internal/safedir"
	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/virtual"
)

// ErrMismatch reports, from Ensure, a finished environment that holds other
// packages than the lockfile names. Nothing was changed.
var ErrMismatch = errors.New("environment holds other packages than the lockfile")

const (
	// ensurePoll is how often Ensure looks at a prefix another process works
	// on.
	ensurePoll = 250 * time.Millisecond
	// maxRaces bounds how often one Ensure looks again because the prefix
	// changed under it.
	maxRaces = 100
)

// Ensure returns nil once prefix holds a finished environment with exactly
// the packages of lf. It is what a program calls each time it starts, to have
// its environment ready:
//
//   - a finished environment is used as it is, without network access;
//   - a missing one, or an empty directory, is filled with InstallLock;
//   - one that another process, or another goroutine, is installing or
//     removing is waited for, until ctx is done;
//   - what a killed installation left is removed with RemoveIncomplete, and
//     installed again.
//
// Any number of callers may ask for the same prefix at once: one installs,
// and the others wait and share the result. If the one that installs fails or
// is killed, another takes over. Progress receives one EventWaiting when
// Ensure starts to wait, otherwise what InstallLock reports, and nothing for
// an environment that is ready.
//
// opt means what it does for InstallLock. BeforeCommit runs only when this
// call installs, and nobody is told that the environment is ready before it
// has succeeded.
//
// Ensure never replaces a finished environment. If one holds other packages
// than lf, by name, version and build, the error wraps ErrMismatch: name the
// prefix after the lockfile (a hash of its bytes, say), so that each has its
// own. Only conda packages are compared, not files, and not what pip or
// BeforeCommit added. A directory that holds something else is
// ErrPrefixNotEmpty.
//
// Errors are InstallLock's, CheckComplete's and RemoveIncomplete's otherwise.
// A failed installation was rolled back and is not tried again. When ctx ends
// while Ensure waits, the error wraps ctx's and ErrPrefixLocked. A killed
// installer's own child processes may outlive it for a moment; see
// RemoveIncomplete. Without a prefix lock (Windows) an installation in
// progress looks like an interrupted one, and Ensure fails with
// errors.ErrUnsupported rather than touch it.
func Ensure(ctx context.Context, prefix string, lf *lock.Lockfile, opt InstallOptions) error {
	return ensure(ctx, prefix, lf, opt, func(string) {})
}

// ensure is Ensure; step is told what it is about to do (tests change the
// prefix there).
func ensure(ctx context.Context, prefix string, lf *lock.Lockfile, opt InstallOptions, step func(string)) error {
	// Find mistakes in the call every time, not only when it installs.
	if lf == nil {
		return fmt.Errorf("goomba: %w: nil lockfile", lock.ErrInvalid)
	}
	if err := lf.Validate(); err != nil {
		return fmt.Errorf("goomba: %w", err)
	}
	if host := virtual.HostPlatform(); lf.Platform != host {
		return fmt.Errorf("goomba: %w: lockfile is for %s, host is %q", ErrPlatform, lf.Platform, host)
	}
	if _, _, err := checkInstall(prefix, opt); err != nil {
		return err
	}
	// An error of the caller's hook is final, whatever it wraps.
	hooked := false
	if hook := opt.BeforeCommit; hook != nil {
		opt.BeforeCommit = func(ctx context.Context, prefix string) error {
			hooked = true
			return hook(ctx, prefix)
		}
	}

	waiting, races := false, 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := CheckComplete(prefix)
		raced := false // somebody changed the prefix as we looked
		switch {
		case err == nil:
			step("compare")
			if err = checkPackages(prefix, lf); err == nil {
				return nil
			}
			raced = CheckComplete(prefix) != nil
		case errors.Is(err, ErrIncomplete):
			step("remove")
			if rerr := RemoveIncomplete(prefix); rerr != nil {
				err = rerr
			}
			raced = !errors.Is(err, ErrMountPoint) &&
				(errors.Is(err, ErrIncomplete) || errors.Is(err, ErrNotIncomplete) || errors.Is(err, fs.ErrNotExist))
		case errors.Is(err, fs.ErrNotExist):
			step("install")
			err = InstallLock(ctx, prefix, lf, opt)
			if err == nil || hooked {
				return err
			}
			raced = errors.Is(err, ErrPrefixNotEmpty) && !holdsOther(prefix)
		}
		pause := ensurePoll
		switch {
		case errors.Is(err, ErrPrefixLocked):
			if !waiting && opt.Progress != nil {
				opt.Progress(Event{Kind: EventWaiting})
			}
			waiting = true
		case raced || errors.Is(err, envdir.ErrReplaced):
			// Look again, but not for ever: a strange file system may give
			// the same answer each time.
			if races++; races > maxRaces {
				return err
			}
			pause = ensurePoll / 50
		default:
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		case <-time.After(pause):
		}
	}
}

// checkPackages compares the finished environment at prefix with lf by the
// names of its conda-meta records, NAME-VERSION-BUILD.json, which costs one
// directory listing where reading the records would cost megabytes.
func checkPackages(prefix string, lf *lock.Lockfile) error {
	resolved, err := safedir.ResolvePath(prefix)
	if err != nil {
		return envdir.WrapError(prefix, err)
	}
	ents, err := os.ReadDir(filepath.Join(resolved, "conda-meta"))
	if err != nil {
		return fmt.Errorf("goomba: prefix %s: %w", resolved, err)
	}
	have := map[string]bool{}
	for _, e := range ents {
		if dist, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			have[dist] = true
		}
	}
	for _, r := range lf.Records() {
		if !have[r.Dist()] {
			return fmt.Errorf("goomba: prefix %s: %w: %s is not installed", resolved, ErrMismatch, r.Dist())
		}
		delete(have, r.Dist())
	}
	if len(have) > 0 {
		return fmt.Errorf("goomba: prefix %s: %w: %s is not in the lockfile", resolved, ErrMismatch, sortedNames(have)[0])
	}
	return nil
}

// holdsOther reports whether prefix is a directory of something that is not
// an environment. It lists the directory before and after it asks, since an
// installation or a removal may be running.
func holdsOther(prefix string) bool {
	full := func() bool {
		ents, err := os.ReadDir(prefix)
		return err == nil && len(ents) > 0
	}
	return full() && errors.Is(CheckComplete(prefix), fs.ErrNotExist) && full()
}

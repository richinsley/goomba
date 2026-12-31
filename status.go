package goomba

import (
	"fmt"

	"github.com/richinsley/goomba/internal/envdir"
)

// CheckComplete reports whether prefix holds a finished environment, for a
// caller that reuses existing environments and must tell one that another
// process is still installing (or removing) from one that a killed process
// left behind; both hold conda-meta/.goomba-incomplete. It returns:
//
//   - nil: the prefix holds conda-meta with a history and no incomplete
//     marker, and no goomba process holds its lock. Environments micromamba
//     or conda made count too (their own locks are not consulted).
//   - ErrPrefixLocked: an InstallLock or a RemoveIncomplete, in this
//     process or another, holds the prefix lock: the prefix is being
//     installed, rolled back or removed.
//   - ErrIncomplete: a goomba transaction was interrupted and nobody holds
//     the lock: the marker is present, or the prefix holds nothing but an
//     empty conda-meta (what a process killed just after creating
//     conda-meta, or just before removing it, leaves). The prefix is
//     unusable; RemoveIncomplete removes it.
//   - an error wrapping fs.ErrNotExist for a prefix that is not an
//     environment: it is missing or an empty directory (InstallLock can
//     create an environment there), or it holds no conda-meta, or a
//     conda-meta with neither the marker nor a history.
//   - an error wrapping fs.ErrExist for a prefix that is a dangling
//     symlink (as mkdir(2) would report).
//   - ErrUnsafePrefix when the prefix or a directory on the way to it could
//     be changed by another user, by the rules InstallLock applies (see
//     package internal/safedir); ErrInvalidOptions for an empty prefix;
//     other errors (ENOTDIR, a conda-meta that is not a directory) as
//     they are.
//
// The prefix is resolved as InstallLock resolves it. CheckComplete creates,
// removes and modifies nothing. Unless the prefix directory is empty, it
// takes the prefix lock, shared and without blocking, then reads the prefix
// again and decides from that second reading: no InstallLock or
// RemoveIncomplete can hold the lock or take it meanwhile, so the marker it
// sees is not one a commit is about to remove. The lock is shared, so that
// concurrent checks do not see each other, and an InstallLock or
// RemoveIncomplete that meets a check holding it waits for it (about 50 ms
// at most) instead of failing. An empty directory, the only kind
// InstallLock takes over, is never locked, so a check cannot delay an
// installation that is starting; an InstallLock that has just taken an
// empty prefix, and not yet created conda-meta, is therefore reported as
// not an environment. CheckComplete is safe for concurrent use.
//
// The answer describes one instant and can change as soon as it is
// returned: a running installation can finish or fail, and another process
// can remove the prefix. An installation downloads its packages before it
// takes the prefix, so while another process is still downloading, a prefix
// it is about to create is reported missing; two callers that both decide
// to create it are kept apart by InstallLock (one gets ErrPrefixLocked or
// ErrPrefixNotEmpty). ErrIncomplete stays true until the prefix is removed,
// since InstallLock refuses a prefix that is not empty; RemoveIncomplete
// removes it under the prefix lock, so callers need not agree among
// themselves who does.
//
// A goomba process killed while it byte-compiles leaves the interpreter it
// started running for a moment: it may still write .pyc files into the
// prefix after CheckComplete reports ErrIncomplete (RemoveIncomplete lists
// the prefix again until it stays empty).
//
// Without flock (Windows) there is no prefix lock: a prefix with the marker
// is ErrIncomplete even while an installation is running, so a caller there
// must not remove it on that answer alone (RemoveIncomplete refuses to,
// with errors.ErrUnsupported).
func CheckComplete(prefix string) error {
	if prefix == "" {
		return fmt.Errorf("goomba: %w: empty prefix", ErrInvalidOptions)
	}
	return envdir.CheckComplete(prefix, nil)
}

// RemoveIncomplete removes a prefix that holds an interrupted goomba
// transaction, one CheckComplete reports as ErrIncomplete. It needs the
// prefix lock (flock), so on platforms without it (Windows) it returns an
// error wrapping errors.ErrUnsupported before it looks at anything: there
// it could not tell an interrupted installation from a running one.
//
// It resolves prefix as InstallLock does, reads it, and removes nothing
// from an empty directory (which it does not lock, so that it cannot
// delay an InstallLock taking it). Otherwise it takes the prefix lock
// exclusively, as InstallLock does: ErrPrefixLocked while another
// InstallLock or RemoveIncomplete holds it; status checks are waited for
// briefly, but under a stream of them it may still get ErrPrefixLocked,
// and may simply be called again. Under the lock it checks that the prefix
// still holds an interrupted transaction; if not, it removes nothing and
// returns an error wrapping ErrNotIncomplete, and also fs.ErrNotExist for a
// prefix that is not an environment.
//
// Then it empties the prefix through the locked directory handle with
// package internal/rmtree: it never follows a symlink and never enters a
// mount point inside the prefix (a volume mounted there is neither
// emptied nor chmod-ed: the removal stops with an error wrapping
// ErrMountPoint that names it, and leaves the prefix marked); and
// it keeps the marker until nothing else is left, so that a removal that
// is itself killed still leaves a prefix CheckComplete reports as
// ErrIncomplete. Last it removes the prefix directory, with rmdir
// semantics and only if it is still the directory it locked, except when
// the prefix is itself a mount point (EBUSY: emptied, kept) or the given
// path reached it through a symlink (emptied, kept, so that the symlink
// still leads to a directory InstallLock can fill). A missing prefix is an
// error wrapping fs.ErrNotExist; a prefix that is not the user's own
// directory is ErrUnsafePrefix.
//
// RemoveIncomplete is safe for concurrent use: calls for the same prefix,
// and InstallLock, exclude each other through the prefix lock, so of two
// callers that both saw ErrIncomplete one removes the prefix and the other
// gets ErrPrefixLocked or, once the prefix is gone, an error wrapping
// fs.ErrNotExist.
func RemoveIncomplete(prefix string) error {
	if envdir.HaveLock && prefix == "" {
		return fmt.Errorf("goomba: %w: empty prefix", ErrInvalidOptions)
	}
	return envdir.RemoveIncomplete(prefix)
}

// RemoveEnvironment removes a finished environment, with everything in it,
// including files no package installed. Only a prefix CheckComplete reports
// as finished is removed; anything else is an error, and nothing is touched
// (an interrupted one is RemoveIncomplete's).
//
// It works as RemoveIncomplete does: under the prefix lock, through the
// locked directory handle, never following a symlink or entering a mount
// point, and marking the prefix first, so that a removal that is killed or
// stopped leaves a prefix CheckComplete reports as ErrIncomplete. It is safe
// for concurrent use.
func RemoveEnvironment(prefix string) error {
	if envdir.HaveLock && prefix == "" {
		return fmt.Errorf("goomba: %w: empty prefix", ErrInvalidOptions)
	}
	return envdir.RemoveEnvironment(prefix)
}

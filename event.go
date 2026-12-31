package goomba

import "fmt"

// EventKind tells what an Event reports.
type EventKind int

// Event kinds, in the order an installation emits them.
const (
	// EventFetched: a package archive is in the cache, verified and
	// extracted. Done counts the packages fetched so far, Total all of
	// them.
	EventFetched EventKind = iota + 1
	// EventLinked: a package was linked into the prefix. Done counts the
	// packages linked so far, Total all of them.
	EventLinked
	// EventCompiling: byte-compilation of Total source files starts; Done
	// is 0.
	EventCompiling
	// EventCompiled: byte-compilation finished; Done is the number of .pyc
	// files present afterwards, Total the number of sources. Done < Total
	// means some sources did not compile (micromamba ignores that too).
	EventCompiled
	// EventDone: the environment is complete. Done and Total are the number
	// of packages.
	EventDone

	// The kinds below report Lock (and the resolve step of Create), which
	// runs before an installation: EventRepodata for each channel, then
	// EventSolving, again both for a retry, then EventSolved.

	// EventRepodata: the index of a channel is open (its shard indexes, or
	// its full repodata.json, for the platform and noarch). Channel is its
	// URL and Prefilter the python-minor prefilter it was loaded with;
	// Done counts the channels open so far in this attempt, Total all of
	// them.
	EventRepodata
	// EventSolving: a solve starts. Prefilter is the python minor series
	// ("3.11") whose incompatible records were dropped while loading, or
	// "" for none; Done is the attempt, 1, or 2 for the retry without the
	// prefilter after the first was unsolvable; Total is the number of
	// attempts the request may take (2 with a prefilter, else 1).
	EventSolving
	// EventSolved: the solve succeeded. Prefilter tells which attempt it
	// was (as for EventSolving); Done and Total are the number of packages
	// in the solution.
	EventSolved

	// EventBeforeCommit: InstallLock is about to call
	// InstallOptions.BeforeCommit (only when it is set); it comes after
	// EventCompiled and before EventDone. Done and Total are the number of
	// packages. (It was added last, so the other kinds keep their values.)
	EventBeforeCommit

	// EventWaiting: Ensure waits for another process, or another call, that
	// is installing or removing the environment. It comes once.
	EventWaiting
)

// String returns the kind's name, e.g. "fetched".
func (k EventKind) String() string {
	switch k {
	case EventFetched:
		return "fetched"
	case EventLinked:
		return "linked"
	case EventCompiling:
		return "compiling"
	case EventCompiled:
		return "compiled"
	case EventDone:
		return "done"
	case EventRepodata:
		return "repodata"
	case EventSolving:
		return "solving"
	case EventSolved:
		return "solved"
	case EventBeforeCommit:
		return "before-commit"
	case EventWaiting:
		return "waiting"
	}
	return fmt.Sprintf("EventKind(%d)", int(k))
}

// Event reports progress of InstallLock, Lock, Create or Ensure. It is a plain
// value.
type Event struct {
	// Kind is what happened.
	Kind EventKind
	// Package is the package concerned, "name-version-build", or "" for
	// events about the whole transaction.
	Package string
	// Channel is the channel URL of an EventRepodata, otherwise "".
	Channel string
	// Prefilter is the python-minor prefilter of an EventRepodata,
	// EventSolving or EventSolved ("3.11", or "" for none), otherwise "".
	Prefilter string
	// Done and Total measure progress; their unit depends on Kind.
	Done, Total int64
}

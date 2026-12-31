package goomba

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/richinsley/goomba/dag"
	"github.com/richinsley/goomba/internal/linkplan"
	"github.com/richinsley/goomba/link"
	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/record"
	"github.com/richinsley/goomba/solve"
	"github.com/richinsley/goomba/spec"
	"github.com/richinsley/goomba/virtual"
)

// ErrNotInstalled reports a package named in a change that the environment
// does not have.
var ErrNotInstalled = errors.New("package is not installed")

// ErrRequired reports a removal that would also take a package the user
// asked for. The error is a *RequiredError.
var ErrRequired = errors.New("package is required")

// RequiredError names the packages that keep others from being removed. It
// unwraps to ErrRequired.
type RequiredError struct {
	// Packages are the packages to remove, sorted.
	Packages []string
	// By are the packages that depend on them, directly or not, and that
	// the environment is kept for (see PlanRemove), sorted.
	By []string
}

func (e *RequiredError) Error() string {
	return fmt.Sprintf("cannot remove %s: required by %s", strings.Join(e.Packages, ", "), strings.Join(e.By, ", "))
}

// Unwrap returns ErrRequired.
func (e *RequiredError) Unwrap() error { return ErrRequired }

// ChangeReason says why a package is part of a Change.
type ChangeReason int

const (
	// ReasonRequested: the package was named by the caller.
	ReasonRequested ChangeReason = iota + 1
	// ReasonDependent: it depends on a package being removed.
	ReasonDependent
	// ReasonOrphan: nothing left in the environment needs it.
	ReasonOrphan
	// ReasonSolve: the solver added or changed it to satisfy the rest.
	ReasonSolve
	// ReasonPython: the package is the same, but the interpreter's
	// site-packages directory moves, so its files must move too.
	ReasonPython
)

func (r ChangeReason) String() string {
	switch r {
	case ReasonRequested:
		return "requested"
	case ReasonDependent:
		return "depends on a removed package"
	case ReasonOrphan:
		return "no longer needed"
	case ReasonSolve:
		return "needed by the change"
	case ReasonPython:
		return "moves with python"
	}
	return "unknown"
}

// ChangeStep is one package's part in a Change. Old is nil for a package
// that is added and New for one that is removed.
type ChangeStep struct {
	Old, New *record.PackageRecord
	Reason   ChangeReason
}

// Name returns the package's name.
func (s ChangeStep) Name() string {
	if s.Old != nil {
		return s.Old.Name
	}
	return s.New.Name
}

// Change is what an update or a removal would do to an environment. It is
// a plan: computing one only reads the environment.
type Change struct {
	// Before and After describe the environment now and as it would be.
	// After.Specs are the specs the user would then have asked for.
	Before, After *lock.Lockfile
	// Steps are the packages that change, sorted by name. None means the
	// environment is already as asked.
	Steps []ChangeStep
	// Affected are the packages that stay as they are but depend, directly
	// or not, on one that is added, replaced or moved, sorted.
	Affected []string

	// asked and dropped are the user's specs and names, for the history.
	asked, dropped []string
}

// Empty reports whether the change would do nothing: no package changes, and
// neither do the specs the user has asked for.
func (c *Change) Empty() bool {
	return len(c.Steps) == 0 && slices.Equal(newUserSpecs(c.Before.Specs).text, newUserSpecs(c.After.Specs).text)
}

// needDims are the dimensions of an install plan that together hold every
// dependency edge, those moved aside to break cycles included.
var needDims = []int{linkplan.DimLink, linkplan.DimCycle}

// envState is an environment as the planner sees it.
type envState struct {
	lf    *lock.Lockfile
	recs  []*record.PackageRecord // sorted by name
	byKey map[string]*record.PackageRecord
	graph *dag.Graph[string]
	specs map[string]string // package name -> the spec the user asked with
	// roots are the packages the environment is kept for: those the user
	// asked for, and those nothing else explains.
	roots map[string]bool
}

// readInstalled reads the finished environment at prefix.
func readInstalled(ctx context.Context, prefix string) (*envState, error) {
	if err := CheckComplete(prefix); err != nil {
		return nil, err
	}
	// Package link takes absolute prefixes only.
	prefix, err := filepath.Abs(prefix)
	if err != nil {
		return nil, fmt.Errorf("goomba: %w", err)
	}
	lf, err := readPrefixLock(ctx, prefix)
	if err != nil {
		return nil, err
	}
	return newInstalled(lf)
}

// readPrefixLock is lock.FromPrefixContext, taking an environment without
// platform-specific packages to be for this machine.
func readPrefixLock(ctx context.Context, prefix string) (*lock.Lockfile, error) {
	recs, err := link.ReadCondaMeta(prefix)
	if err != nil {
		return nil, fmt.Errorf("goomba: %w", err)
	}
	platform := virtual.HostPlatform()
	for _, r := range recs {
		if r.Record.Subdir != "noarch" {
			platform = "" // inferred from the records
		}
	}
	lf, err := lock.FromPrefixContext(ctx, prefix, platform)
	if err != nil {
		return nil, fmt.Errorf("goomba: %w", err)
	}
	return lf, nil
}

func newInstalled(lf *lock.Lockfile) (*envState, error) {
	in := &envState{lf: lf, recs: lf.Records(), byKey: map[string]*record.PackageRecord{}, specs: map[string]string{}, roots: map[string]bool{}}
	slices.SortFunc(in.recs, func(a, b *record.PackageRecord) int { return strings.Compare(a.Name, b.Name) })
	var err error
	if in.graph, err = needGraph(in.recs); err != nil {
		return nil, err
	}
	for _, r := range in.recs {
		in.byKey[r.Name] = r
	}
	for _, s := range lf.Specs {
		ms, err := spec.ParseMatchSpec(s)
		if err != nil || !ms.Name.IsExact() {
			return nil, fmt.Errorf("goomba: %w: the environment's requested spec %q does not name a package", lock.ErrInvalid, s)
		}
		if name := ms.Name.String(); in.byKey[name] != nil {
			in.specs[name] = s
			in.roots[name] = true
		}
	}
	// Packages nothing depends on, then whatever is still unexplained (a
	// cycle nothing else needs): an environment installed from an explicit
	// file records no specs, and a package left over from earlier is not
	// this change's to remove.
	for _, r := range in.recs {
		if len(in.graph.DescendentsAcross(needDims, r.Name)) == 0 {
			in.roots[r.Name] = true
		}
	}
	needed := in.needed(nil)
	for _, r := range in.recs {
		if !needed[r.Name] {
			in.roots[r.Name] = true
		}
	}
	return in, nil
}

func needGraph(recs []*record.PackageRecord) (*dag.Graph[string], error) {
	sc, err := linkplan.ScanSpecs(recs)
	if err != nil {
		return nil, err
	}
	p, err := linkplan.New(recs, sc)
	if err != nil {
		return nil, err
	}
	return p.Graph, nil
}

// needed returns the roots outside gone and everything they depend on.
func (in *envState) needed(gone map[string]bool) map[string]bool {
	out := map[string]bool{}
	for r := range in.roots {
		if gone[r] {
			continue
		}
		out[r] = true
		for _, d := range in.graph.AscendentsAcross(needDims, r) {
			out[d] = true
		}
	}
	return out
}

// PlanRemove works out what removing the named packages from the
// environment at prefix would do. It needs no channel and no solver, and
// changes nothing.
//
// Packages that depend on a removed one go with it. If those include a
// package the environment is kept for, PlanRemove fails with a
// *RequiredError, unless cascade is set. An environment is kept for the
// packages the user asked for (requested_spec in conda-meta) and for those
// nothing else in it needs. Packages that only the removed ones needed are
// removed too; packages that were already unneeded stay.
//
// A name that is not installed is an error wrapping ErrNotInstalled, and an
// environment that is not finished fails as in CheckComplete.
func PlanRemove(ctx context.Context, prefix string, names []string, cascade bool) (*Change, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("goomba: %w: no packages to remove", ErrInvalidOptions)
	}
	in, err := readInstalled(ctx, prefix)
	if err != nil {
		return nil, err
	}
	return in.planRemove(names, cascade)
}

func (in *envState) planRemove(names []string, cascade bool) (*Change, error) {
	reason := map[string]ChangeReason{}
	gone := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(n)
		if in.byKey[n] == nil {
			return nil, fmt.Errorf("goomba: %w: %q", ErrNotInstalled, n)
		}
		gone[n], reason[n] = true, ReasonRequested
	}
	targets := sortedNames(gone)
	var by []string
	for _, n := range targets {
		for _, d := range in.graph.DescendentsAcross(needDims, n) {
			if gone[d] {
				continue
			}
			gone[d], reason[d] = true, ReasonDependent
			if in.roots[d] {
				by = append(by, d)
			}
		}
	}
	if len(by) > 0 && !cascade {
		slices.Sort(by)
		return nil, fmt.Errorf("goomba: %w", &RequiredError{Packages: targets, By: by})
	}
	needed := in.needed(gone)
	var keep []*record.PackageRecord
	for _, r := range in.recs {
		switch {
		case gone[r.Name]:
		case !needed[r.Name]:
			reason[r.Name] = ReasonOrphan
		default:
			keep = append(keep, r)
		}
	}
	var specs []string
	for _, r := range keep {
		if s, ok := in.specs[r.Name]; ok {
			specs = append(specs, s)
		}
	}
	after, err := lock.FromRecords(in.lf.Platform, in.lf.Channels, specs, map[string]string{}, keep)
	if err != nil {
		return nil, fmt.Errorf("goomba: %w", err)
	}
	c, err := in.diff(after, func(n string) ChangeReason { return reason[n] })
	if err != nil {
		return nil, err
	}
	c.dropped = targets
	return c, nil
}

// UpdateOptions says what PlanUpdate should change.
type UpdateOptions struct {
	// Lock configures the solve: channels, index cache, virtual packages.
	// Its Specs are ignored, and its Platform must be "" or the
	// environment's.
	Lock LockOptions
	// Update are installed packages to move to the best version allowed: a
	// name alone ("numpy") keeps the spec the package was asked for with,
	// if any; a spec with more ("numpy>=2") replaces it.
	Update []string
	// Install are specs to add, each in place of the one the package was
	// asked for with, if any ("numpy" alone drops "numpy=1.26"). A package
	// that is already installed and matches stays as it is.
	Install []string
	// All updates every package.
	All bool
	// Prune also removes packages that nothing in the new environment
	// needs. Without it they stay, as long as what they need does: a
	// package installed with pip may use them, which goomba cannot see.
	Prune bool
}

// PlanUpdate works out what updating or adding packages would do to the
// environment at prefix. It solves for the whole environment, preferring
// the installed build of every package not named, so others change only if
// they must. A named package gets the version a fresh solve would give it,
// even where that means changing packages that need the old one. Python keeps
// its minor version unless it is named, with All too: packages pip installed
// live in that version's directory. PlanUpdate reads the index cache and the channels, and changes nothing
// in the environment.
//
// Packages the new solution does not need stay if they still fit in it, and
// are removed if not, or if opt.Prune is set. Errors are PlanRemove's and
// Lock's.
func PlanUpdate(ctx context.Context, prefix string, opt UpdateOptions) (*Change, error) {
	if len(opt.Update) == 0 && len(opt.Install) == 0 && !opt.All {
		return nil, fmt.Errorf("goomba: %w: nothing to update or install", ErrInvalidOptions)
	}
	in, err := readInstalled(ctx, prefix)
	if err != nil {
		return nil, err
	}
	if p := opt.Lock.Platform; p != "" && p != in.lf.Platform {
		return nil, fmt.Errorf("goomba: %w: the environment is for %s, not %s", ErrPlatform, in.lf.Platform, p)
	}
	opt.Lock.Platform = in.lf.Platform

	specs := map[string]string{}
	for n, s := range in.specs {
		specs[n] = s
	}
	named := map[string]bool{}
	free := map[string]bool{} // not held at the installed build
	for _, l := range []struct {
		specs  []string
		update bool
	}{{opt.Update, true}, {opt.Install, false}} {
		for _, s := range l.specs {
			ms, err := spec.ParseMatchSpec(s)
			if err != nil {
				return nil, fmt.Errorf("goomba: %w: spec %q: %v", ErrInvalidOptions, s, err)
			}
			if !ms.Name.IsExact() {
				return nil, fmt.Errorf("goomba: %w: spec %q does not name one package", ErrInvalidOptions, s)
			}
			name := ms.Name.String()
			if named[name] {
				return nil, fmt.Errorf("goomba: %w: package %q is named twice", ErrInvalidOptions, name)
			}
			named[name] = true
			if l.update {
				if in.byKey[name] == nil {
					return nil, fmt.Errorf("goomba: %w: %q", ErrNotInstalled, name)
				}
				free[name] = true
			}
			if ms.String() != name || !l.update {
				specs[name] = s
			}
		}
	}

	after := sortedValues(specs)
	solveFor := slices.Clone(after)
	var favored []*record.PackageRecord
	for _, r := range in.recs {
		// With Prune, what the user asked for explains everything, if the
		// environment records it.
		if in.roots[r.Name] && specs[r.Name] == "" && !(opt.Prune && len(in.specs) > 0) {
			solveFor = append(solveFor, r.Name)
		}
		if !opt.All && !free[r.Name] {
			favored = append(favored, r)
		}
	}
	opt.Lock.Specs = solveFor
	opt.Lock.Constraints = slices.Clone(opt.Lock.Constraints)
	if py := in.byKey["python"]; py != nil && !named["python"] {
		opt.Lock.Constraints = append(opt.Lock.Constraints, "python="+link.ShortPythonVersion(py.Version))
	}
	if len(free) > 0 && !opt.All {
		// An installed package that is preferred can hold a named one back
		// (an old pandas needs an old numpy), so first find the version the
		// named ones would have in a fresh solve, then ask for exactly that.
		fresh, _, err := lockSpecs(ctx, opt.Lock, nil)
		if err != nil {
			return nil, err
		}
		for _, r := range fresh.Records() {
			if !free[r.Name] {
				continue
			}
			newer, err := isNewer(r, in.byKey[r.Name])
			if err != nil {
				return nil, err
			}
			if newer {
				opt.Lock.Constraints = append(opt.Lock.Constraints, r.Name+"=="+r.Version)
			}
		}
	}
	lf, virt, err := lockSpecs(ctx, opt.Lock, favored)
	if err != nil {
		return nil, err
	}
	recs := lf.Records()
	if !opt.Prune {
		if recs, err = in.keepUnneeded(recs, solve.Request{Virtual: virt, Constraints: opt.Lock.Constraints, ChannelAlias: opt.Lock.ChannelAlias}); err != nil {
			return nil, err
		}
	}
	channels := slices.Clone(lf.Channels)
	for _, ch := range in.lf.Channels {
		if !slices.ContainsFunc(channels, func(o string) bool { return channelKey(o) == channelKey(ch) }) {
			channels = append(channels, ch) // of a package that stays
		}
	}
	if lf, err = lock.FromRecords(lf.Platform, channels, after, lf.Virtual, recs); err != nil {
		return nil, fmt.Errorf("goomba: %w", err)
	}
	c, err := in.diff(lf, func(n string) ChangeReason {
		if named[n] {
			return ReasonRequested
		}
		return ReasonSolve
	})
	if err != nil {
		return nil, err
	}
	for _, n := range sortedNames(named) {
		s := specs[n]
		if s == "" {
			s = n
		}
		c.asked = append(c.asked, s)
	}
	if opt.All {
		c.asked = after
	}
	return c, nil
}

// keepUnneeded adds to the solution recs the installed packages it does not
// have, dependencies first, each only if everything still fits together.
func (in *envState) keepUnneeded(recs []*record.PackageRecord, req solve.Request) ([]*record.PackageRecord, error) {
	have := map[string]bool{}
	for _, r := range recs {
		have[r.Name] = true
	}
	for _, layer := range in.graph.Layers(linkplan.DimLink) {
		for _, n := range layer {
			if have[n] {
				continue
			}
			with := append(slices.Clone(recs), in.byKey[n])
			err := solve.Validate(req, with)
			if errors.Is(err, solve.ErrInvalidSolution) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("goomba: %w", err)
			}
			recs = with
		}
	}
	return recs, nil
}

// diff compares the environment with after. why gives the reason for a
// package that is added, replaced or, if it knows one, removed.
func (in *envState) diff(after *lock.Lockfile, why func(string) ChangeReason) (*Change, error) {
	c := &Change{Before: in.lf, After: after}
	next := after.Records()
	slices.SortFunc(next, func(a, b *record.PackageRecord) int { return strings.Compare(a.Name, b.Name) })
	byName := map[string]*record.PackageRecord{}
	for _, r := range next {
		byName[r.Name] = r
	}
	moved, err := sitePackagesMoved(in.byKey["python"], byName["python"], in.lf.Platform)
	if err != nil {
		return nil, err
	}
	var touched []string
	for _, r := range next {
		old := in.byKey[r.Name]
		switch {
		case old == nil || !samePackage(old, r):
			c.Steps = append(c.Steps, ChangeStep{Old: old, New: r, Reason: why(r.Name)})
		case moved && r.Noarch == "python":
			c.Steps = append(c.Steps, ChangeStep{Old: old, New: r, Reason: ReasonPython})
		default:
			continue
		}
		touched = append(touched, r.Name)
	}
	for _, r := range in.recs {
		if byName[r.Name] != nil {
			continue
		}
		reason := why(r.Name)
		if reason == ReasonSolve {
			reason = ReasonOrphan
		}
		c.Steps = append(c.Steps, ChangeStep{Old: r, Reason: reason})
	}
	slices.SortFunc(c.Steps, func(a, b ChangeStep) int { return strings.Compare(a.Name(), b.Name()) })

	if len(touched) > 0 {
		g, err := needGraph(next)
		if err != nil {
			return nil, err
		}
		affected := map[string]bool{}
		for _, n := range touched {
			for _, d := range g.DescendentsAcross(needDims, n) {
				affected[d] = true
			}
		}
		for _, n := range touched {
			delete(affected, n)
		}
		c.Affected = sortedNames(affected)
	}
	return c, nil
}

// isNewer reports whether a has a higher version than b.
func isNewer(a, b *record.PackageRecord) (bool, error) {
	va, err := spec.ParseVersion(a.Version)
	if err != nil {
		return false, fmt.Errorf("goomba: %s: %w", a.Dist(), err)
	}
	vb, err := spec.ParseVersion(b.Version)
	if err != nil {
		return false, fmt.Errorf("goomba: %s: %w", b.Dist(), err)
	}
	return va.Compare(vb) > 0, nil
}

// samePackage reports whether two locked records are the same archive.
func samePackage(a, b *record.PackageRecord) bool {
	return a.URL == b.URL && a.SHA256 == b.SHA256
}

// sitePackagesMoved reports whether replacing python moves site-packages,
// which moves the files of every noarch: python package.
func sitePackagesMoved(old, new *record.PackageRecord, platform string) (bool, error) {
	if old == nil || new == nil || samePackage(old, new) {
		return false, nil
	}
	a, err := link.NewPythonInfo(old, platform)
	if err != nil {
		return false, fmt.Errorf("goomba: %w", err)
	}
	b, err := link.NewPythonInfo(new, platform)
	if err != nil {
		return false, fmt.Errorf("goomba: %w", err)
	}
	return a.SitePackagesPath != b.SitePackagesPath, nil
}

func sortedNames(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortedValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

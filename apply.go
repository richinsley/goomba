package goomba

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/richinsley/goomba/fetch"
	"github.com/richinsley/goomba/internal/envcheck"
	"github.com/richinsley/goomba/internal/envdir"
	"github.com/richinsley/goomba/internal/linkplan"
	"github.com/richinsley/goomba/internal/pycompile"
	"github.com/richinsley/goomba/internal/staging"
	"github.com/richinsley/goomba/link"
	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/record"
	"github.com/richinsley/goomba/virtual"
)

// ApplyChange carries out c, a Change that PlanUpdate or PlanRemove worked
// out for the environment at prefix.
//
// The environment is never half changed. ApplyChange copies it to a
// directory beside it (.goomba-change-<name>; the copy shares the files'
// data), makes the change there, and then exchanges the two directories in
// one step. An error, a cancellation or a kill before that step leaves the
// environment as it was; after it, the environment is the new one. A kill
// can also leave the directory beside it, which holds nothing of use and
// which the next change removes. An error wrapping ErrOldNotRemoved means
// that the change was made.
//
// Files that no package installed are kept, wherever they are in the prefix,
// as they are when the change starts. A new package that needs the path of
// one fails with link.ErrExists. If anything but Python's __pycache__
// directories changes in the environment while the change is prepared,
// ApplyChange fails with ErrChanged rather than lose it. Programs should not
// write into the prefix meanwhile all the same: a last moment remains
// between that check and the exchange. A process that runs from the
// environment, or in a directory of it, keeps the old files it has open.
//
// Every new archive is verified as in InstallLock, and opt means the same,
// except that BeforeCommit is not supported (ErrInvalidOptions) and Virtual
// is checked for the new packages only. Package scripts are never run. The
// environment must still be the one c was planned for (ErrChanged). Two
// packages that install the same path are a *ClobberError; so is removing a
// package whose file another one also installed.
//
// It needs a file system that can exchange two directories (Linux: ext4,
// XFS, Btrfs, tmpfs, overlayfs; macOS: APFS) and write access to the
// directory above the prefix; elsewhere it fails, before changing anything,
// with an error wrapping errors.ErrUnsupported. The prefix must not be a
// mount point or hold one (ErrMountPoint).
//
// ApplyChange is safe for concurrent use. It holds the prefix lock while it
// works, so another change, or CheckComplete, gets ErrPrefixLocked.
func ApplyChange(ctx context.Context, prefix string, c *Change, opt InstallOptions) error {
	return applyChange(ctx, prefix, c, opt, func(string) {})
}

// applyChange is ApplyChange; step is told each stage reached (tests stop or
// kill the process there).
func applyChange(ctx context.Context, prefix string, c *Change, opt InstallOptions, step func(string)) (err error) {
	switch {
	case c == nil || c.Before == nil || c.After == nil:
		return fmt.Errorf("goomba: %w: no change", ErrInvalidOptions)
	case opt.BeforeCommit != nil:
		return fmt.Errorf("goomba: %w: BeforeCommit is not supported when changing an environment", ErrInvalidOptions)
	case !staging.Supported || !envdir.HaveLock:
		return fmt.Errorf("goomba: change environment %s: %w on this platform", prefix, errors.ErrUnsupported)
	}
	if opt.Cmd == "" {
		opt.Cmd = "goomba change"
	}
	prefix, cmd, err := checkInstall(prefix, opt)
	if err != nil {
		return err
	}
	if c.Empty() {
		return ctx.Err()
	}
	if err := c.After.Validate(); err != nil {
		return fmt.Errorf("goomba: %w", err)
	}
	if host := virtual.HostPlatform(); c.After.Platform != host {
		return fmt.Errorf("goomba: %w: environment is for %s, host is %q", ErrPlatform, c.After.Platform, host)
	}
	conc := opt.Concurrency
	if conc == 0 {
		conc = runtime.NumCPU()
	}
	conc = min(conc, maxConcurrency)

	// A panic in Progress cancels the change and is raised again here.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var panicked atomic.Pointer[progressPanic]
	defer func() {
		if p := panicked.Load(); p != nil {
			panic(p.value)
		}
	}()
	emit := func(e Event) {
		if opt.Progress == nil {
			return
		}
		defer func() {
			if r := recover(); r != nil {
				panicked.CompareAndSwap(nil, &progressPanic{value: r})
				cancel()
			}
		}()
		opt.Progress(e)
	}

	// 1. Plan the new packages.
	after := c.After.Records()
	slices.SortFunc(after, func(a, b *record.PackageRecord) int { return cmp.Compare(a.Name, b.Name) })
	sc, err := linkplan.ScanSpecs(after)
	if err != nil {
		return err
	}
	plan, err := linkplan.New(after, sc)
	if err != nil {
		return err
	}
	isNew, isOld := map[string]bool{}, map[string]bool{}
	for _, s := range c.Steps {
		isNew[s.Name()] = s.New != nil
		isOld[s.Name()] = s.Old != nil
	}
	var recs []*record.PackageRecord // the packages to link, in link order
	var layers [][]int               // indexes into recs
	var py *link.PythonInfo
	var pyErr error
	for _, l := range plan.Layers {
		var layer []int
		for _, i := range l {
			if isNew[after[i].Name] {
				layer = append(layer, len(recs))
				recs = append(recs, after[i])
			}
		}
		layers = append(layers, layer)
	}
	for _, r := range after {
		if r.Name == "python" {
			if py, pyErr = link.NewPythonInfo(r, c.After.Platform); pyErr != nil {
				pyErr = fmt.Errorf("goomba: %w", pyErr)
			}
		}
	}
	if len(recs) > 0 {
		virt := opt.Virtual
		if virt == nil {
			if virt, err = virtual.Detect(ctx, virtual.Options{Platform: c.After.Platform}); err != nil {
				return fmt.Errorf("goomba: detect virtual packages: %w", err)
			}
		}
		hv, err := newHostVirtual(virt)
		if err != nil {
			return err
		}
		nsc, err := linkplan.ScanSpecs(recs)
		if err != nil {
			return err
		}
		if err := hv.check(recs, nsc); err != nil {
			return err
		}
	}
	if err := CheckComplete(prefix); err != nil {
		return err
	}

	// 2. Fetch, before anything is locked.
	dists := make([]string, len(recs))
	dirs := make([]string, len(recs))
	total := int64(len(recs))
	cache := &fetch.Cache{Dir: opt.PkgsDir, Client: opt.Client}
	var fetched atomic.Int64
	err = runBounded(ctx, len(recs), conc, func(ctx context.Context, i int) error {
		dists[i] = recs[i].Dist()
		d, err := cache.Extracted(ctx, recs[i])
		if err != nil {
			return fmt.Errorf("goomba: fetch %s: %w", dists[i], err)
		}
		dirs[i] = d
		emit(Event{Kind: EventFetched, Package: dists[i], Done: fetched.Add(1), Total: total})
		return nil
	})
	if err != nil {
		return err
	}
	step("fetched")

	// 3. Lock the environment and check that it is still the planned one.
	fail := func(err error) error { return fmt.Errorf("goomba: change %s: %w", prefix, err) }
	oldDir, oldInfo, err := lockFinished(prefix)
	if err != nil {
		return err
	}
	defer func() { envdir.Unlock(oldDir) }()
	now, err := readPrefixLock(ctx, prefix)
	if err != nil {
		return err
	}
	if !samePackages(now, c.Before) {
		return fail(fmt.Errorf("%w: its packages are not the ones the change was planned for", ErrChanged))
	}
	parent, err := os.Lstat(filepath.Dir(prefix))
	if err != nil {
		return fail(err)
	}
	if a, _, _ := staging.FileID(oldInfo); true {
		if b, _, _ := staging.FileID(parent); a != b {
			return fail(fmt.Errorf("%w: the environment itself is mounted there", ErrMountPoint))
		}
	}
	metas, err := link.ReadCondaMeta(prefix)
	if err != nil {
		return fmt.Errorf("goomba: %w", err)
	}

	// 4. Copy it.
	was, err := staging.TreeState(ctx, prefix)
	if err != nil {
		return fail(err)
	}
	st, err := staging.Open(prefix)
	if err != nil {
		return err
	}
	exchanged := false
	defer func() {
		if exchanged {
			return
		}
		if rerr := st.Remove(); rerr != nil && err != nil {
			err = errors.Join(err, fmt.Errorf("goomba: remove %s: %w", st.Dir, rerr))
		}
	}()
	if err := staging.Clone(ctx, prefix, st.Env); err != nil {
		return fail(err)
	}
	newDir, err := envdir.LockDir(st.Env)
	if err != nil {
		return fail(err)
	}
	defer func() { envdir.Unlock(newDir) }()
	step("copied")

	// 5. Check the paths: the packages that stay, then the new ones.
	user := newUserSpecs(c.After.Specs)
	linkOptions := func(i int) link.Options {
		return link.Options{
			Prefix:        st.Env,
			FinalPrefix:   prefix,
			Platform:      c.After.Platform,
			Python:        py,
			AllowScripts:  opt.AllowScripts,
			RequestedSpec: user.requested(recs[i].Name),
		}
	}
	cl := claims{}
	names := slices.Clone(dists) // of the claims' packages
	for _, m := range metas {
		if isOld[m.Record.Name] {
			continue
		}
		cl.addInstalled(len(names), m)
		names = append(names, m.Record.Dist())
	}
	for _, m := range metas {
		if !isOld[m.Record.Name] {
			continue
		}
		for _, p := range installedPaths(m) {
			if o := cl.get(p.path).file; p.kind == claimFile && o >= 0 {
				return fmt.Errorf("goomba: %w", &ClobberError{Path: p.path, Packages: [2]string{names[o], m.Record.Dist()}})
			}
		}
	}
	dests := make([][]dest, len(recs))
	for i, r := range recs {
		planned, err := link.PlannedPaths(ctx, dirs[i], r, linkOptions(i))
		if err != nil {
			if errors.Is(err, link.ErrNoPython) && pyErr != nil {
				return pyErr
			}
			return fmt.Errorf("goomba: %w", err)
		}
		dests[i] = plannedDests(planned)
		if err := cl.add(i, dests[i], names); err != nil {
			return err
		}
	}

	// 6. Unlink, dependents first.
	removed, err := unlinkOrder(c.Before, isOld)
	if err != nil {
		return err
	}
	for _, r := range removed {
		if err := link.Unlink(ctx, st.Env, r); err != nil {
			return fmt.Errorf("goomba: %w", err)
		}
	}
	// A .pyc file no package owns, at a path a new package installs: Python
	// wrote it, and will again.
	for i := range recs {
		for _, d := range dests[i] {
			if path.Base(path.Dir(d.path)) != "__pycache__" || !strings.HasSuffix(d.path, ".pyc") {
				continue
			}
			if _, _, err := envcheck.Resolve(st.Env, path.Dir(d.path)); err != nil {
				return fail(err)
			}
			if err := os.Remove(filepath.Join(st.Env, filepath.FromSlash(d.path))); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fail(err)
			}
		}
	}
	step("unlinked")

	// 7. Link.
	insts := make([]*link.Installed, len(recs))
	var linked atomic.Int64
	for _, layer := range layers {
		err = runBounded(ctx, len(layer), conc, func(ctx context.Context, k int) error {
			i := layer[k]
			inst, err := link.Link(ctx, dirs[i], recs[i], linkOptions(i))
			if err != nil {
				if errors.Is(err, link.ErrExists) {
					if ce := cl.attributeExistsError(st.Env, i, err, dests[i], names); ce != nil {
						return fmt.Errorf("goomba: link %s: %w", dists[i], ce)
					}
				}
				return fmt.Errorf("goomba: %w", err)
			}
			insts[i] = inst
			emit(Event{Kind: EventLinked, Package: dists[i], Done: linked.Add(1), Total: total})
			return nil
		})
		if err != nil {
			return err
		}
	}
	// Symlink digests; this also checks that the new symlinks stay inside.
	if err = envcheck.RehashSymlinks(ctx, st.Env, insts); err != nil {
		return err
	}
	if err = closeNewDirs(st.Env, insts); err != nil {
		return err
	}
	step("linked")

	// 8. Byte-compile.
	if opt.CompilePyc && py != nil {
		var sources []string
		for _, in := range insts {
			sources = append(sources, in.PythonSources...)
		}
		if len(sources) > 0 {
			emit(Event{Kind: EventCompiling, Total: int64(len(sources))})
			if err = ctx.Err(); err != nil {
				return err
			}
			if isNew["python"] {
				err = envcheck.Interpreter(st.Env, py, dirs, insts)
			} else {
				err = checkInterpreter(st.Env, py, metas)
			}
			if err != nil {
				return err
			}
			res, err := pycompile.Compile(ctx, st.Env, prefix, py, sources, conc)
			if err != nil {
				return err
			}
			emit(Event{Kind: EventCompiled, Done: int64(res.Compiled), Total: int64(res.Total)})
		}
	}
	step("compiled")

	// 9. conda-meta and history.
	for i, r := range recs {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = fillFromIndex(r, insts[i].Index); err != nil {
			return fmt.Errorf("goomba: %s: %w", dists[i], err)
		}
		if r.Size == 0 {
			if fi, serr := os.Lstat(filepath.Join(filepath.Dir(dirs[i]), r.Fn)); serr == nil && fi.Mode().IsRegular() {
				r.Size = fi.Size()
			}
		}
		if err = link.WriteCondaMeta(st.Env, r, insts[i], linkOptions(i)); err != nil {
			return fmt.Errorf("goomba: %w", err)
		}
		if err = dropGroupWrite(filepath.Join(st.Env, "conda-meta", dists[i]+".json")); err != nil {
			return err
		}
	}
	for _, m := range metas {
		if isOld[m.Record.Name] {
			continue
		}
		have := newUserSpecs(nil)
		if m.RequestedSpec != "" {
			have = newUserSpecs([]string{m.RequestedSpec})
		}
		if want := user.requested(m.Record.Name); want != have.requested(m.Record.Name) {
			if err = link.SetRequestedSpec(st.Env, m.Record, want); err != nil {
				return fmt.Errorf("goomba: %w", err)
			}
		}
	}
	entry := link.HistoryEntry{Time: time.Now(), Cmd: cmd, Removed: removed, Added: recs, Update: newUserSpecs(c.asked).text, Remove: c.dropped}
	if err = link.AppendHistoryEntry(st.Env, entry); err != nil {
		return fmt.Errorf("goomba: %w", err)
	}
	if err = dropGroupWrite(filepath.Join(st.Env, "conda-meta", "history")); err != nil {
		return err
	}
	step("recorded")

	// 10. Make it durable, check that nothing was lost, and exchange.
	if err = staging.Sync(newDir); err != nil {
		return fail(fmt.Errorf("sync: %w", err))
	}
	is, err := staging.TreeState(ctx, prefix)
	if err != nil {
		return fail(err)
	}
	if p := staging.FirstDifference(was, is); p != "" {
		return fail(fmt.Errorf("%w: something else changed %s", ErrChanged, p))
	}
	if fi, err := os.Lstat(prefix); err != nil || !os.SameFile(fi, oldInfo) {
		return fail(fmt.Errorf("%w: the environment was replaced", ErrChanged))
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	step("ready")
	if err = staging.Exchange(st.Env, prefix); err != nil {
		return fail(err)
	}
	exchanged = true
	step("exchanged")
	if d, err := os.Open(filepath.Dir(prefix)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	rerr := st.Remove()
	emit(Event{Kind: EventDone, Done: total, Total: total})
	if rerr != nil {
		return fmt.Errorf("goomba: %w: %w", ErrOldNotRemoved, rerr)
	}
	return nil
}

// lockFinished opens and locks the finished environment at the resolved
// path prefix.
func lockFinished(prefix string) (*os.File, fs.FileInfo, error) {
	fail := func(err error) error { return fmt.Errorf("goomba: prefix %s: %w", prefix, err) }
	d, fi, err := envdir.OpenDir(prefix)
	if err != nil {
		return nil, nil, err
	}
	if err := envdir.LockOpen(d); err != nil {
		d.Close()
		return nil, nil, fail(err)
	}
	st, err := envdir.ReadState(d)
	if err == nil {
		err = st.Verdict()
	}
	if err == nil {
		// Another change may have exchanged it before the lock was taken.
		if now, lerr := os.Lstat(prefix); lerr != nil || !os.SameFile(now, fi) {
			err = fmt.Errorf("%w: it was replaced while it was being locked", ErrChanged)
		}
	}
	if err != nil {
		envdir.Unlock(d)
		return nil, nil, fail(err)
	}
	return d, fi, nil
}

// samePackages reports whether two lockfiles hold the same archives.
func samePackages(a, b *lock.Lockfile) bool {
	ra, rb := a.Records(), b.Records()
	if len(ra) != len(rb) {
		return false
	}
	have := map[string]*record.PackageRecord{}
	for _, r := range ra {
		have[r.Name] = r
	}
	for _, r := range rb {
		if o := have[r.Name]; o == nil || !samePackage(o, r) {
			return false
		}
	}
	return true
}

// unlinkOrder returns the packages of lf named in gone, dependents first.
func unlinkOrder(lf *lock.Lockfile, gone map[string]bool) ([]*record.PackageRecord, error) {
	recs := lf.Records()
	slices.SortFunc(recs, func(a, b *record.PackageRecord) int { return cmp.Compare(a.Name, b.Name) })
	sc, err := linkplan.ScanSpecs(recs)
	if err != nil {
		return nil, err
	}
	p, err := linkplan.New(recs, sc)
	if err != nil {
		return nil, err
	}
	var out []*record.PackageRecord
	for _, layer := range slices.Backward(p.Layers) {
		for _, i := range layer {
			if gone[recs[i].Name] {
				out = append(out, recs[i])
			}
		}
	}
	return out, nil
}

// installedPaths lists the paths an installed package's record holds.
func installedPaths(m *link.CondaMetaRecord) []dest {
	var out []dest
	if len(m.Paths) == 0 {
		for _, f := range m.Files {
			out = append(out, dest{path: f, kind: claimFile})
		}
	}
	for _, p := range m.Paths {
		kind := claimFile
		if p.PathType == link.PathDirectory {
			kind = claimDir
		}
		out = append(out, dest{path: p.Path, kind: kind})
	}
	return out
}

// addInstalled records the paths of a package that is installed and stays.
// Unlike add it accepts a path another installed package has too: conda and
// micromamba allow that.
func (c claims) addInstalled(pkg int, m *link.CondaMetaRecord) {
	for _, d := range installedPaths(m) {
		for dir := path.Dir(d.path); dir != "." && dir != "/"; dir = path.Dir(dir) {
			cl := c.get(dir)
			cl.addDir(pkg)
			c[dir] = cl
		}
		cl := c.get(d.path)
		if d.kind == claimDir {
			cl.addDir(pkg)
		} else {
			cl.file = pkg
		}
		c[d.path] = cl
	}
}

// closeNewDirs takes group and other write permission off the directories
// that hold new files, which link creates as the umask allows.
func closeNewDirs(prefix string, insts []*link.Installed) error {
	dirs := map[string]bool{}
	for _, in := range insts {
		for _, p := range in.Paths {
			d := path.Dir(p.Path)
			if p.PathType == link.PathDirectory {
				d = p.Path
			}
			for ; d != "." && d != "/" && !dirs[d]; d = path.Dir(d) {
				dirs[d] = true
			}
		}
	}
	for _, d := range sortedNames(dirs) {
		abs := filepath.Join(prefix, filepath.FromSlash(d))
		fi, err := os.Lstat(abs)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
			continue // a __pycache__ to come, or a symlink to a directory
		}
		if err != nil {
			return fmt.Errorf("goomba: %w", err)
		}
		if perm := fi.Mode().Perm(); perm&0o022 != 0 {
			if err := os.Chmod(abs, perm&^0o022); err != nil {
				return fmt.Errorf("goomba: %w", err)
			}
		}
	}
	return nil
}

// checkInterpreter is envcheck.Interpreter for an interpreter that was already
// in the environment: it must resolve to a regular file, inside the prefix,
// that an installed package lists. Its contents are not compared: whoever
// could change them could change the record too, and it is the interpreter
// the user runs.
func checkInterpreter(prefix string, py *link.PythonInfo, metas []*link.CondaMetaRecord) error {
	fail := func(format string, a ...any) error {
		return fmt.Errorf("goomba: compile .pyc: %w: "+format, append([]any{ErrCompilePyc}, a...)...)
	}
	final, exists, err := envcheck.Resolve(prefix, py.Executable)
	if err != nil || !exists {
		return fail("interpreter %s not found (%v)", py.Executable, err)
	}
	if fi, err := os.Lstat(filepath.Join(prefix, filepath.FromSlash(final))); err != nil || !fi.Mode().IsRegular() {
		return fail("interpreter %s is not a regular file", final)
	}
	for _, m := range metas {
		for _, p := range installedPaths(m) {
			if p.path == final && p.kind == claimFile {
				return nil
			}
		}
	}
	return fail("interpreter %s resolves to %s, which no installed package lists", py.Executable, final)
}

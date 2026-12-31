// Package staging prepares a change to an environment in a copy beside it, and
// exchanges the two directories in one step.
package staging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/richinsley/goomba/internal/envdir"
	"github.com/richinsley/goomba/internal/rmtree"
	"github.com/richinsley/goomba/internal/safedir"
)

// DirPrefix names the directory beside an environment in which a change
// to it is prepared: DirPrefix + the environment's own name.
const DirPrefix = ".goomba-change-"

// markerName is the file that identifies such a directory. It is created
// first and removed last.
const markerName = "goomba-change"

// Stage is the private directory beside a prefix that holds the new
// environment until it is exchanged with the prefix, and the old one
// afterwards. Whatever a killed goomba leaves there is of no use to anyone:
// the environment at the prefix is complete, old or new.
//
// Only the holder of the prefix lock may use it.
type Stage struct {
	Dir string // <parent>/.goomba-change-<name>
	Env string // Dir/env
}

// Open makes the stage for prefix, removing one a killed goomba left,
// and checks that the file system can exchange directories.
func Open(prefix string) (_ *Stage, err error) {
	s := &Stage{Dir: filepath.Join(filepath.Dir(prefix), DirPrefix+filepath.Base(prefix))}
	s.Env = filepath.Join(s.Dir, "env")
	fail := func(err error) error { return fmt.Errorf("goomba: prepare the change in %s: %w", s.Dir, err) }
	if err := s.Remove(); err != nil {
		return nil, fail(err)
	}
	if err := os.Mkdir(s.Dir, 0o700); err != nil {
		return nil, fail(err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Remove())
		}
	}()
	const text = "goomba is changing the environment beside this directory; if no goomba process is running, this directory is left over and may be removed\n"
	if err := os.WriteFile(filepath.Join(s.Dir, markerName), []byte(text), 0o600); err != nil {
		return nil, fail(err)
	}
	a, b := filepath.Join(s.Dir, "probe-a"), filepath.Join(s.Dir, "probe-b")
	for _, p := range []string{a, b} {
		if err := os.Mkdir(p, 0o700); err != nil {
			return nil, fail(err)
		}
	}
	if err := Exchange(a, b); err != nil {
		return nil, fail(err)
	}
	for _, p := range []string{a, b} {
		if err := os.Remove(p); err != nil {
			return nil, fail(err)
		}
	}
	return s, nil
}

// Remove removes the stage and what is in it, the marker last. A missing
// stage is not an error. A directory without the marker is only removed if
// it is empty: it is not goomba's.
func (s *Stage) Remove() error {
	fi, err := os.Lstat(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s: %w", s.Dir, envdir.ErrNotADir)
	}
	if err := safedir.CheckOwnDir(s.Dir, fi); err != nil {
		return err
	}
	marker := filepath.Join(s.Dir, markerName)
	if mfi, err := os.Lstat(marker); errors.Is(err, fs.ErrNotExist) {
		if err := os.Remove(s.Dir); err != nil {
			return fmt.Errorf("%s was not made by goomba, or something else is in it: %w", s.Dir, err)
		}
		return nil
	} else if err != nil {
		return err
	} else if !mfi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", marker)
	}
	for range 3 { // a killed goomba's interpreter may still be writing
		if err = rmtree.RemoveAll(s.Env); err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	for _, p := range []string{"probe-a", "probe-b", markerName} {
		if err := os.Remove(filepath.Join(s.Dir, p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.Remove(s.Dir)
}

// FileState is what tells whether a file was changed.
type FileState struct {
	mode  fs.FileMode
	size  int64
	mtime int64
	ino   uint64
}

// TreeState lists what is in the directory root, without following
// symlinks: files by their state, directories only as such. What Python
// itself writes while the environment is in use (__pycache__) is left out.
// A mount point inside root is an error wrapping rmtree.ErrMountPoint.
func TreeState(ctx context.Context, root string) (map[string]FileState, error) {
	top, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	dev, _, ok := FileID(top)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	out := map[string]FileState{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		fdev, ino, _ := FileID(fi)
		if fdev != dev {
			return fmt.Errorf("%s: %w", p, rmtree.ErrMountPoint)
		}
		if strings.Contains(p, string(filepath.Separator)+"__pycache__") {
			return nil
		}
		st := FileState{mode: fi.Mode(), ino: ino}
		if !d.IsDir() {
			st.size, st.mtime = fi.Size(), fi.ModTime().UnixNano()
		}
		out[p] = st
		return nil
	})
	return out, err
}

// FirstDifference returns the first path, in name order, at which a and b
// differ, or "".
func FirstDifference(a, b map[string]FileState) string {
	first := ""
	note := func(p string) {
		if first == "" || p < first {
			first = p
		}
	}
	for p, st := range a {
		if o, ok := b[p]; !ok || o != st {
			note(p)
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			note(p)
		}
	}
	return first
}

// LinkTree makes dst, which must not exist, a copy of the directory src with
// its files hard linked. A file that cannot be linked (another user's, too
// many links) is copied, and so is what conda-meta holds beside the package
// records, because the history is appended to in place.
func LinkTree(ctx context.Context, src, dst string) error {
	type dirMode struct {
		path string
		mode fs.FileMode
	}
	var dirs []dirMode
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		q := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			dirs = append(dirs, dirMode{q, fi.Mode()})
			return os.Mkdir(q, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, q)
		case d.Type().IsRegular() && filepath.Dir(rel) == "conda-meta" && !strings.HasSuffix(rel, ".json"):
			return copyRegular(p, q)
		}
		err = os.Link(p, q)
		if d.Type().IsRegular() && (errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EMLINK)) {
			return copyRegular(p, q)
		}
		return err
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i].path, dirs[i].mode); err != nil {
			return err
		}
	}
	return nil
}

// copyRegular copies the regular file src, with its mode and time, to dst,
// which must not exist.
func copyRegular(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", src)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(fi.Mode().Perm())
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	}
	return err
}

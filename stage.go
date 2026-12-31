package goomba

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

	"github.com/richinsley/goomba/internal/rmtree"
	"github.com/richinsley/goomba/internal/safedir"
)

// stagePrefix names the directory beside an environment in which a change
// to it is prepared: stagePrefix + the environment's own name.
const stagePrefix = ".goomba-change-"

// stageMarker is the file that identifies such a directory. It is created
// first and removed last.
const stageMarker = "goomba-change"

// stage is the private directory beside a prefix that holds the new
// environment until it is exchanged with the prefix, and the old one
// afterwards. Whatever a killed goomba leaves there is of no use to anyone:
// the environment at the prefix is complete, old or new.
//
// Only the holder of the prefix lock may use it.
type stage struct {
	dir string // <parent>/.goomba-change-<name>
	env string // dir/env
}

// openStage makes the stage for prefix, removing one a killed goomba left,
// and checks that the file system can exchange directories.
func openStage(prefix string) (_ *stage, err error) {
	s := &stage{dir: filepath.Join(filepath.Dir(prefix), stagePrefix+filepath.Base(prefix))}
	s.env = filepath.Join(s.dir, "env")
	fail := func(err error) error { return fmt.Errorf("goomba: prepare the change in %s: %w", s.dir, err) }
	if err := s.remove(); err != nil {
		return nil, fail(err)
	}
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return nil, fail(err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.remove())
		}
	}()
	const text = "goomba is changing the environment beside this directory; if no goomba process is running, this directory is left over and may be removed\n"
	if err := os.WriteFile(filepath.Join(s.dir, stageMarker), []byte(text), 0o600); err != nil {
		return nil, fail(err)
	}
	a, b := filepath.Join(s.dir, "probe-a"), filepath.Join(s.dir, "probe-b")
	for _, p := range []string{a, b} {
		if err := os.Mkdir(p, 0o700); err != nil {
			return nil, fail(err)
		}
	}
	if err := exchangeDirs(a, b); err != nil {
		return nil, fail(err)
	}
	for _, p := range []string{a, b} {
		if err := os.Remove(p); err != nil {
			return nil, fail(err)
		}
	}
	return s, nil
}

// remove removes the stage and what is in it, the marker last. A missing
// stage is not an error. A directory without the marker is only removed if
// it is empty: it is not goomba's.
func (s *stage) remove() error {
	fi, err := os.Lstat(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s: %w", s.dir, errNotADir)
	}
	if err := safedir.CheckOwnDir(s.dir, fi); err != nil {
		return err
	}
	marker := filepath.Join(s.dir, stageMarker)
	if mfi, err := os.Lstat(marker); errors.Is(err, fs.ErrNotExist) {
		if err := os.Remove(s.dir); err != nil {
			return fmt.Errorf("%s was not made by goomba, or something else is in it: %w", s.dir, err)
		}
		return nil
	} else if err != nil {
		return err
	} else if !mfi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", marker)
	}
	for range 3 { // a killed goomba's interpreter may still be writing
		if err = rmtree.RemoveAll(s.env); err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	for _, p := range []string{"probe-a", "probe-b", stageMarker} {
		if err := os.Remove(filepath.Join(s.dir, p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.Remove(s.dir)
}

// fileState is what tells whether a file was changed.
type fileState struct {
	mode  fs.FileMode
	size  int64
	mtime int64
	ino   uint64
}

// treeState lists what is in the directory root, without following
// symlinks: files by their state, directories only as such. What Python
// itself writes while the environment is in use (__pycache__) is left out.
// A mount point inside root is an error wrapping ErrMountPoint.
func treeState(ctx context.Context, root string) (map[string]fileState, error) {
	top, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	dev, _, ok := fileID(top)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	out := map[string]fileState{}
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
		fdev, ino, _ := fileID(fi)
		if fdev != dev {
			return fmt.Errorf("%s: %w", p, ErrMountPoint)
		}
		if strings.Contains(p, string(filepath.Separator)+"__pycache__") {
			return nil
		}
		st := fileState{mode: fi.Mode(), ino: ino}
		if !d.IsDir() {
			st.size, st.mtime = fi.Size(), fi.ModTime().UnixNano()
		}
		out[p] = st
		return nil
	})
	return out, err
}

// firstDifference returns the first path, in name order, at which a and b
// differ, or "".
func firstDifference(a, b map[string]fileState) string {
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

// linkTree makes dst, which must not exist, a copy of the directory src with
// its files hard linked. A file that cannot be linked (another user's, too
// many links) is copied, and so is what conda-meta holds beside the package
// records, because the history is appended to in place.
func linkTree(ctx context.Context, src, dst string) error {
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

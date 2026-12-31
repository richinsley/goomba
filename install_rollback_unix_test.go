//go:build unix

package goomba

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// TestRollbackSymlinkPrefix: a prefix that is a symlink to an empty
// directory is emptied on failure; the symlink and its neighbours stay.
func TestRollbackSymlinkPrefix(t *testing.T) {
	cb := newChannel(t)
	bad := cb.lockfile(t, nil, cancelEnv(t, fakePython(t, t.TempDir(), 3))...)
	root := t.TempDir()
	target := filepath.Join(root, "real")
	must(t, os.Mkdir(target, 0o755))
	must(t, os.WriteFile(filepath.Join(root, "keep"), []byte("user data"), 0o644))
	prefix := filepath.Join(root, "env")
	must(t, os.Symlink("real", prefix))
	err := InstallLock(context.Background(), prefix, bad, cb.options(t))
	if !errors.Is(err, ErrCompilePyc) {
		t.Fatalf("err = %v", err)
	}
	if fi, err := os.Lstat(prefix); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink prefix gone: %v", err)
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Errorf("target not emptied: %v", ents)
	}
	if b, err := os.ReadFile(filepath.Join(root, "keep")); err != nil || string(b) != "user data" {
		t.Errorf("neighbour damaged: %v", err)
	}
}

// TestRollbackParentSwapped (N9): the prefix's parent is replaced by a
// symlink to a directory holding user data under the same name during the
// install; the rollback, working through the locked handle, does not touch
// that data.
func TestRollbackParentSwapped(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "existing"}[existing], func(t *testing.T) {
			cb := newChannel(t)
			bad := cb.lockfile(t, nil, cancelEnv(t, fakePython(t, t.TempDir(), 3))...)
			root := t.TempDir()
			parent := filepath.Join(root, "p")
			must(t, os.Mkdir(parent, 0o755))
			prefix := filepath.Join(parent, "env")
			if existing {
				must(t, os.Mkdir(prefix, 0o755))
			}
			victim := filepath.Join(root, "victim")
			must(t, os.MkdirAll(filepath.Join(victim, "env", "conda-meta"), 0o755))
			must(t, os.WriteFile(filepath.Join(victim, "env", "precious"), []byte("x"), 0o644))
			opt := cb.options(t)
			var once atomic.Bool
			opt.Progress = func(e Event) {
				if e.Kind == EventCompiling && once.CompareAndSwap(false, true) {
					must(t, os.Rename(parent, filepath.Join(root, "p-moved")))
					must(t, os.Symlink("victim", parent))
				}
			}
			err := InstallLock(context.Background(), prefix, bad, opt)
			if err == nil {
				t.Fatal("install succeeded")
			}
			if _, err := os.Stat(filepath.Join(victim, "env", "precious")); err != nil {
				t.Errorf("rollback deleted user data: %v", err)
			}
			// The moved prefix itself was emptied through its handle.
			if ents, _ := os.ReadDir(filepath.Join(root, "p-moved", "env")); len(ents) != 0 {
				t.Errorf("moved prefix not emptied: %v", ents)
			}
		})
	}
}

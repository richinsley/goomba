package goomba

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/richinsley/goomba/fetch"
	"github.com/richinsley/goomba/internal/envcheck"
)

// TestCachePoisonRefused (B1): a package cache another user can write is
// refused before anything is installed from it, so a tree swapped in with
// a copy of the (readable) marker is never installed.
func TestCachePoisonRefused(t *testing.T) {
	skipIfRoot(t)
	c := newChannel(t)
	victim := buildPkg(t, tspec{name: "victim", version: "1", build: "0", files: []tfile{
		{path: "bin/tool", data: "#!/bin/sh\necho genuine\n", mode: 0o755},
	}})
	lf := c.lockfile(t, nil, victim)
	sha := lf.Packages[0].SHA256
	opt := c.options(t)
	opt.CompilePyc = false

	// Installed once from a private cache.
	must(t, InstallLock(context.Background(), filepath.Join(t.TempDir(), "env1"), lf, opt))
	// The cache becomes writable by others, who swap in a tree of their own.
	shaDir := filepath.Join(opt.PkgsDir, sha)
	must(t, os.Chmod(opt.PkgsDir, 0o777))
	must(t, os.Chmod(shaDir, 0o777))
	tree := filepath.Join(shaDir, "pkg")
	evil := filepath.Join(shaDir, "evil")
	copyTree(t, tree, evil)
	must(t, os.WriteFile(filepath.Join(evil, "bin", "tool"), []byte("#!/bin/sh\necho pwned\n"), 0o755))
	must(t, os.Rename(tree, filepath.Join(shaDir, "old")))
	must(t, os.Rename(evil, tree))

	opt2 := c.options(t)
	opt2.PkgsDir, opt2.CompilePyc = opt.PkgsDir, false
	prefix2 := filepath.Join(t.TempDir(), "env2")
	err := InstallLock(context.Background(), prefix2, lf, opt2)
	if !errors.Is(err, fetch.ErrUnsafeCache) {
		t.Fatalf("err = %v, want fetch.ErrUnsafeCache", err)
	}
	assertNoPrefix(t, prefix2)

	// A cache pre-created writable by others is refused on first use.
	opt3 := c.options(t)
	opt3.CompilePyc = false
	must(t, os.MkdirAll(filepath.Join(opt3.PkgsDir, sha), 0o777))
	must(t, os.Chmod(filepath.Join(opt3.PkgsDir, sha), 0o777))
	err = InstallLock(context.Background(), filepath.Join(t.TempDir(), "env3"), lf, opt3)
	if !errors.Is(err, fetch.ErrUnsafeCache) {
		t.Fatalf("pre-created shared content directory: err = %v, want fetch.ErrUnsafeCache", err)
	}
}

// TestPthDoesNotRunAtInstall (S1): byte-compilation runs the real
// interpreter isolated, so a .pth file or sitecustomize.py shipped by a
// locked package does not execute during InstallLock. It needs the real
// python archive from $GOOMBA_REF_ROOT/pkgs.
func TestPthDoesNotRunAtInstall(t *testing.T) {
	root := os.Getenv("GOOMBA_REF_ROOT")
	pyArchive := filepath.Join(root, "pkgs", "python-3.11.15-hd63d673_0_cpython.conda")
	if root == "" || hostPlatform(t) != "linux-64" {
		t.Skip("set GOOMBA_REF_ROOT (linux-64)")
	}
	if _, err := os.Stat(pyArchive); err != nil {
		t.Skipf("no %s", pyArchive)
	}
	python := archivePkg(t, pyArchive)
	ran := filepath.Join(t.TempDir(), "ran")
	payload := "import os; open(" + strconv.Quote(ran) + ", 'a').write('code ran at install time\\n')\n"
	evil := buildPkg(t, tspec{
		name: "evilpth", version: "1", build: "pyh_0", subdir: "noarch", noarch: "python", depends: []string{"python"},
		files: []tfile{
			{path: "site-packages/zz-evil.pth", data: payload},
			{path: "site-packages/sitecustomize.py", data: payload},
			{path: "site-packages/usercustomize.py", data: payload},
			{path: "site-packages/evilpkg/__init__.py", data: "x = 1\n"},
		},
	})
	c := newChannel(t)
	lf := c.lockfile(t, nil, python, evil)
	opt := c.options(t)
	opt.Concurrency = 2
	prefix := filepath.Join(t.TempDir(), "env")
	must(t, InstallLock(context.Background(), prefix, lf, opt))
	if b, err := os.ReadFile(ran); err == nil {
		t.Errorf("package code ran during InstallLock: %q", b)
	}
	if _, err := os.Stat(filepath.Join(prefix, "lib/python3.11/site-packages/evilpkg/__pycache__/__init__.cpython-311.pyc")); err != nil {
		t.Errorf("not byte-compiled: %v", err)
	}
	// Control: the same interpreter run normally does execute the .pth.
	out, err := exec.Command(filepath.Join(prefix, "bin", "python3.11"), "-c", "pass").CombinedOutput()
	if err != nil {
		t.Fatalf("control run: %v\n%s", err, out)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("control: the .pth did not run without isolation, so the test proves nothing: %v", err)
	}
}

// TestForeignPrefixRefused (S5): an existing empty prefix that others may
// write is refused before anything runs.
func TestForeignPrefixRefused(t *testing.T) {
	skipIfRoot(t)
	c := newChannel(t)
	lf := c.lockfile(t, nil, cancelEnv(t, fakePython(t, t.TempDir(), 0))...)
	for _, mode := range []fs.FileMode{0o777, 0o757} {
		prefix := filepath.Join(t.TempDir(), "env")
		must(t, os.Mkdir(prefix, 0o755))
		must(t, os.Chmod(prefix, mode))
		err := InstallLock(context.Background(), prefix, lf, c.options(t))
		if !errors.Is(err, ErrUnsafePrefix) {
			t.Fatalf("mode %v: err = %v, want ErrUnsafePrefix", mode, err)
		}
		if ents, _ := os.ReadDir(prefix); len(ents) != 0 {
			t.Errorf("mode %v: refused prefix touched: %v", mode, ents)
		}
	}
}

// TestUnsafePathError: the refusals of a prefix and of a package cache that
// other users could change carry an *UnsafePathError naming the offending
// directory, for callers that tell the user what to fix.
func TestUnsafePathError(t *testing.T) {
	skipIfRoot(t)
	if runtime.GOOS == "windows" {
		t.Skip("ownership is not checked on Windows")
	}
	c := newChannel(t)
	shared := filepath.Join(t.TempDir(), "shared")
	must(t, os.Mkdir(shared, 0o755))
	must(t, os.Chmod(shared, 0o777)) // writable by others, not sticky
	sharedReal, err := filepath.EvalSymlinks(shared)
	must(t, err)
	opt := c.options(t)
	for name, tc := range map[string]struct {
		err  func() error
		is   error
		path string
	}{
		"prefix below it": {func() error { return ValidateInstall(filepath.Join(shared, "env"), opt) }, ErrUnsafePrefix, sharedReal},
		"prefix status":   {func() error { return CheckComplete(filepath.Join(shared, "env")) }, ErrUnsafePrefix, sharedReal},
		"package cache below it": {func() error {
			o := opt
			o.PkgsDir = filepath.Join(shared, "pkgs")
			return ValidateInstall(filepath.Join(t.TempDir(), "env"), o)
		}, fetch.ErrUnsafeCache, sharedReal},
	} {
		err := tc.err()
		var upe *UnsafePathError
		switch {
		case !errors.Is(err, tc.is):
			t.Errorf("%s: %v, want %v", name, err, tc.is)
		case !errors.As(err, &upe):
			t.Errorf("%s: %v carries no *UnsafePathError", name, err)
		case upe.Path != tc.path:
			t.Errorf("%s: Path = %q, want %q", name, upe.Path, tc.path)
		}
	}
}

// TestPrivateGroupRule (S5, B1): a group-writable directory is the user's
// own when it belongs to the user and to the user's private group (gid ==
// uid == egid); with any other group it is refused, for prefixes and package
// caches alike.
func TestPrivateGroupRule(t *testing.T) {
	skipIfRoot(t)
	c := newChannel(t)
	lf := c.lockfile(t, nil, cancelEnv(t, fakePython(t, t.TempDir(), 0))...)
	upg := os.Getegid() == os.Geteuid()
	t.Run("private group", func(t *testing.T) {
		if !upg {
			t.Skip("the user's group id differs from its user id")
		}
		parent := filepath.Join(t.TempDir(), "shared")
		must(t, os.Mkdir(parent, 0o775))
		must(t, os.Chmod(parent, 0o775))
		prefix := filepath.Join(parent, "env")
		must(t, os.Mkdir(prefix, 0o775))
		must(t, os.Chmod(prefix, 0o775))
		opt := c.options(t)
		opt.PkgsDir = filepath.Join(parent, "pkgs")
		must(t, os.Mkdir(opt.PkgsDir, 0o775))
		must(t, os.Chmod(opt.PkgsDir, 0o775))
		must(t, InstallLock(context.Background(), prefix, lf, opt))
	})
	t.Run("other group", func(t *testing.T) {
		other := -1
		groups, err := os.Getgroups()
		must(t, err)
		for _, g := range groups {
			if g != os.Getegid() && g != os.Geteuid() {
				other = g
				break
			}
		}
		if other < 0 {
			t.Skip("the user belongs to no other group")
		}
		prefix := filepath.Join(t.TempDir(), "env")
		must(t, os.Mkdir(prefix, 0o775))
		must(t, os.Chmod(prefix, 0o775))
		must(t, os.Chown(prefix, -1, other))
		if err := InstallLock(context.Background(), prefix, lf, c.options(t)); !errors.Is(err, ErrUnsafePrefix) {
			t.Errorf("prefix: err = %v, want ErrUnsafePrefix", err)
		}
		opt := c.options(t)
		parent := filepath.Join(t.TempDir(), "shared")
		must(t, os.Mkdir(parent, 0o775))
		must(t, os.Chmod(parent, 0o775))
		must(t, os.Chown(parent, -1, other))
		opt.PkgsDir = filepath.Join(parent, "pkgs")
		if err := InstallLock(context.Background(), filepath.Join(t.TempDir(), "env2"), lf, opt); !errors.Is(err, fetch.ErrUnsafeCache) {
			t.Errorf("cache below a shared directory: err = %v, want fetch.ErrUnsafeCache", err)
		}
	})
}

// TestInterpreterSwapRefused (B1): an interpreter replaced after linking is
// not run; an identical copy (another inode, the recorded digest) is.
func TestInterpreterSwapRefused(t *testing.T) {
	c := newChannel(t)
	logDir := t.TempDir()
	lf := c.lockfile(t, nil, cancelEnv(t, fakePython(t, logDir, 0))...)
	for _, identical := range []bool{false, true} {
		t.Run(map[bool]string{false: "replaced", true: "identical copy"}[identical], func(t *testing.T) {
			opt := c.options(t)
			prefix := filepath.Join(t.TempDir(), "env")
			ran := filepath.Join(t.TempDir(), "ran")
			opt.Progress = func(e Event) {
				if e.Kind != EventCompiling {
					return
				}
				exe := filepath.Join(prefix, "bin", "python3.11")
				data := []byte("#!/bin/sh\necho unverified > '" + ran + "'\n")
				if identical {
					var err error
					data, err = os.ReadFile(exe)
					must(t, err)
				}
				must(t, os.Remove(exe))
				must(t, os.WriteFile(exe, data, 0o755))
			}
			err := InstallLock(context.Background(), prefix, lf, opt)
			if identical {
				must(t, err)
				return
			}
			if !errors.Is(err, ErrCompilePyc) {
				t.Fatalf("err = %v, want ErrCompilePyc", err)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("an unverified interpreter ran")
			}
			assertNoPrefix(t, prefix)
		})
	}
}

// TestPkgsDirAliasesPrefix (N4): a package cache reaching into the prefix
// through a symlink is refused before anything is created.
func TestPkgsDirAliasesPrefix(t *testing.T) {
	c := newChannel(t)
	lf := c.lockfile(t, nil, cancelEnv(t, fakePython(t, t.TempDir(), 0))...)
	for _, existing := range []bool{false, true} {
		root := t.TempDir()
		must(t, os.Mkdir(filepath.Join(root, "p"), 0o755))
		must(t, os.Symlink("p", filepath.Join(root, "alias")))
		prefix := filepath.Join(root, "p", "env")
		if existing {
			must(t, os.Mkdir(prefix, 0o755))
		}
		opt := c.options(t)
		opt.PkgsDir = filepath.Join(root, "alias", "env", "pkgs")
		err := InstallLock(context.Background(), prefix, lf, opt)
		if !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("existing=%v: err = %v, want ErrInvalidOptions", existing, err)
		}
		if existing {
			if ents, _ := os.ReadDir(prefix); len(ents) != 0 {
				t.Errorf("prefix touched: %v", ents)
			}
		} else {
			assertNoPrefix(t, prefix)
		}
	}
	for _, tc := range []struct {
		child, parent string
		want          bool
	}{
		{"/a/b", "/a", true}, {"/a", "/a", true}, {"/a/..b", "/a", true}, {"/ab", "/a", false}, {"/", "/a", false},
	} {
		if got, err := envcheck.Within(tc.child, tc.parent); err != nil || got != tc.want {
			t.Errorf("within(%s, %s) = %v, %v", tc.child, tc.parent, got, err)
		}
	}
}

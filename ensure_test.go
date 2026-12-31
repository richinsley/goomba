package goomba

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/richinsley/goomba/internal/envdir"
	"github.com/richinsley/goomba/lock"
)

func skipWithoutLock(t *testing.T) {
	t.Helper()
	if !envdir.HaveLock {
		t.Skip("no prefix lock on this platform")
	}
}

func TestEnsure(t *testing.T) {
	skipWithoutLock(t)
	c := newChannel(t)
	pkgs := cancelEnv(t, fakePython(t, tempDir(t), 0, "pip"))
	lf := c.lockfile(t, []string{"pip"}, pkgs...)
	ctx := ctxT(t)
	ready := func(t *testing.T, prefix string) {
		t.Helper()
		must(t, CheckComplete(prefix))
		must(t, checkPackages(prefix, lf))
	}

	t.Run("installs, then reuses offline", func(t *testing.T) {
		prefix := filepath.Join(tempDir(t), "a", "env")
		opt := c.options(t)
		hooks := 0
		opt.BeforeCommit = func(context.Context, string) error { hooks++; return nil }
		must(t, Ensure(ctx, prefix, lf, opt))
		ready(t, prefix)
		before, hits := statSnapshot(t, prefix), c.totalHits()
		var log kindLog
		opt.Progress = log.add
		must(t, Ensure(ctx, prefix, lf, opt))
		if hooks != 1 || c.totalHits() != hits || len(log.snapshot()) != 0 || statSnapshot(t, prefix) != before {
			t.Errorf("reuse did something: %d hooks, %d requests, events %v", hooks, c.totalHits()-hits, log.snapshot())
		}
		// Files of pip or the user's do not matter.
		must(t, os.WriteFile(filepath.Join(prefix, "mine"), nil, 0o644))
		must(t, Ensure(ctx, prefix, lf, opt))
	})
	t.Run("relative path, empty directory", func(t *testing.T) {
		dir := tempDir(t)
		t.Chdir(dir)
		must(t, os.Mkdir("env", 0o755))
		must(t, Ensure(ctx, "env", lf, c.options(t)))
		ready(t, filepath.Join(dir, "env"))
	})
	t.Run("clears an interrupted installation", func(t *testing.T) {
		prefix := incompletePrefix(t)
		must(t, os.WriteFile(filepath.Join(prefix, "lib", "leftover"), nil, 0o644))
		must(t, Ensure(ctx, prefix, lf, c.options(t)))
		ready(t, prefix)
		if _, err := os.Stat(filepath.Join(prefix, "lib", "leftover")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a file of the interrupted installation is still there: %v", err)
		}
	})
	t.Run("through a symlink", func(t *testing.T) {
		prefix := incompletePrefix(t)
		link := filepath.Join(tempDir(t), "link")
		must(t, os.Symlink(prefix, link))
		must(t, Ensure(ctx, link, lf, c.options(t)))
		ready(t, prefix)
		must(t, Ensure(ctx, link, lf, c.options(t)))
	})
	t.Run("other packages", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			have []testPkg
			want string
		}{
			{"one too few", pkgs[:len(pkgs)-1], "is not installed"},
			{"one too many", append(slices.Clone(pkgs), buildPkg(t, tspec{name: "zzz", version: "1", build: "0",
				subdir: "noarch", noarch: "generic", files: []tfile{{path: "z", data: "z"}}})), "zzz-1-0 is not in the lockfile"},
		} {
			prefix := filepath.Join(tempDir(t), "env")
			must(t, InstallLock(ctx, prefix, c.lockfile(t, nil, tc.have...), c.options(t)))
			before := statSnapshot(t, prefix)
			err := Ensure(ctx, prefix, lf, c.options(t))
			if !errors.Is(err, ErrMismatch) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want ErrMismatch, %q", tc.name, err, tc.want)
			}
			if statSnapshot(t, prefix) != before {
				t.Errorf("%s: the environment was changed", tc.name)
			}
		}
	})
	t.Run("a directory of something else", func(t *testing.T) {
		prefix := tempDir(t)
		must(t, os.WriteFile(filepath.Join(prefix, "thesis.txt"), []byte("x"), 0o644))
		if err := Ensure(ctx, prefix, lf, c.options(t)); !errors.Is(err, ErrPrefixNotEmpty) {
			t.Errorf("err = %v, want ErrPrefixNotEmpty", err)
		}
		if _, err := os.Stat(filepath.Join(prefix, "thesis.txt")); err != nil {
			t.Error(err)
		}
	})
	t.Run("a hook's error is final", func(t *testing.T) {
		prefix := filepath.Join(tempDir(t), "env")
		opt := c.options(t)
		calls := 0
		opt.BeforeCommit = func(context.Context, string) error { calls++; return ErrPrefixLocked }
		if err := Ensure(ctx, prefix, lf, opt); !errors.Is(err, ErrPrefixLocked) || calls != 1 {
			t.Errorf("err = %v after %d calls, want the hook's after one", err, calls)
		}
		assertNoPrefix(t, prefix)
	})
	t.Run("mistakes show on a ready environment too", func(t *testing.T) {
		prefix := filepath.Join(tempDir(t), "env")
		must(t, Ensure(ctx, prefix, lf, c.options(t)))
		other := *lf
		other.Platform = "linux-ppc64le"
		done, cancel := context.WithCancel(ctx)
		cancel()
		for _, tc := range []struct {
			ctx    context.Context
			prefix string
			lf     *lock.Lockfile
			opt    InstallOptions
			want   error
		}{
			{ctx, prefix, nil, c.options(t), lock.ErrInvalid},
			{ctx, prefix, &lock.Lockfile{}, c.options(t), lock.ErrInvalid},
			{ctx, prefix, lf, InstallOptions{}, ErrInvalidOptions},
			{ctx, "", lf, c.options(t), ErrInvalidOptions},
			{done, prefix, lf, c.options(t), context.Canceled},
		} {
			if err := Ensure(tc.ctx, tc.prefix, tc.lf, tc.opt); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		}
	})
	t.Run("waits until ctx ends", func(t *testing.T) {
		prefix := incompletePrefix(t)
		d, err := envdir.LockDir(prefix)
		must(t, err)
		defer envdir.Unlock(d)
		short, cancel := context.WithTimeout(ctx, 3*ensurePoll)
		defer cancel()
		opt := c.options(t)
		var log kindLog
		opt.Progress = log.add
		err = Ensure(short, prefix, lf, opt)
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrPrefixLocked) {
			t.Errorf("err = %v, want DeadlineExceeded and ErrPrefixLocked", err)
		}
		if k := log.snapshot(); !slices.Equal(k, []EventKind{EventWaiting}) {
			t.Errorf("events %v, want one waiting", k)
		}
	})
}

// What Ensure is about to act on changes at the last moment.
func TestEnsureRaces(t *testing.T) {
	skipWithoutLock(t)
	c := newChannel(t)
	lf := c.lockfile(t, []string{"pip"}, cancelEnv(t, fakePython(t, tempDir(t), 0, "pip"))...)
	opt := c.options(t)
	for _, tc := range []struct {
		name, step string
		start      func(prefix string)
		change     func(prefix string)
	}{
		{"removed before it is compared", "compare",
			func(p string) { must(t, InstallLock(ctxT(t), p, lf, opt)) },
			func(p string) { must(t, RemoveEnvironment(p)) }},
		{"interrupted, removed by another", "remove",
			func(p string) {
				must(t, os.MkdirAll(p, 0o700))
				must(t, os.Mkdir(filepath.Join(p, "conda-meta"), 0o755))
			},
			func(p string) { must(t, RemoveIncomplete(p)) }},
		{"interrupted, installed again by another", "remove",
			func(p string) {
				must(t, os.MkdirAll(p, 0o700))
				must(t, os.Mkdir(filepath.Join(p, "conda-meta"), 0o755))
			},
			func(p string) { must(t, RemoveIncomplete(p)); must(t, InstallLock(ctxT(t), p, lf, opt)) }},
		{"missing, installed by another", "install",
			func(string) {},
			func(p string) { must(t, InstallLock(ctxT(t), p, lf, opt)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := filepath.Join(tempDir(t), "env")
			tc.start(prefix)
			changed := false
			must(t, ensure(ctxT(t), prefix, lf, opt, func(s string) {
				if s == tc.step && !changed {
					changed = true
					tc.change(prefix)
				}
			}))
			if !changed {
				t.Error("the step was not reached")
			}
			must(t, checkPackages(prefix, lf))
		})
	}
}

// Many callers at once, some of whom fail in their own last step: one
// installation is committed, and every other caller ends with it.
func TestEnsureTogether(t *testing.T) {
	skipWithoutLock(t)
	c := newChannel(t)
	lf := c.lockfile(t, []string{"pip"}, cancelEnv(t, fakePython(t, tempDir(t), 0, "pip"))...)
	errHook := errors.New("pip failed")
	opt := c.options(t)
	rounds := 12
	if testing.Short() {
		rounds = 4
	}
	for round := range rounds {
		var prefix string
		if round%2 == 0 {
			prefix = filepath.Join(tempDir(t), "made", "too", "env") // parents come and go
		} else {
			prefix = incompletePrefix(t)
		}
		var hooks, committed, failed atomic.Int32
		var wg sync.WaitGroup
		for i := range 2 * runtime.NumCPU() {
			wg.Add(1)
			go func() {
				defer wg.Done()
				o := opt
				o.BeforeCommit = func(context.Context, string) error {
					if hooks.Add(1) <= 2 {
						return errHook
					}
					committed.Add(1)
					return nil
				}
				switch err := Ensure(ctxT(t), prefix, lf, o); {
				case errors.Is(err, errHook):
					failed.Add(1)
				case err != nil:
					t.Errorf("round %d, caller %d: %v", round, i, err)
				default:
					if err := checkPackages(prefix, lf); err != nil {
						t.Errorf("round %d, caller %d: told ready, but %v", round, i, err)
					}
				}
			}()
		}
		wg.Wait()
		if committed.Load() != 1 || failed.Load() != 2 {
			t.Errorf("round %d: %d installations committed and %d failed, want 1 and 2", round, committed.Load(), failed.Load())
		}
		if err := CheckComplete(prefix); err != nil {
			t.Errorf("round %d: %v", round, err)
		}
	}
}

// An environment that is removed again and again is never reported ready with
// something missing, and Ensure gives no error of a lost race.
func TestEnsureWhileRemoved(t *testing.T) {
	skipWithoutLock(t)
	c := newChannel(t)
	lf := c.lockfile(t, []string{"pip"}, cancelEnv(t, fakePython(t, tempDir(t), 0, "pip"))...)
	prefix := filepath.Join(tempDir(t), "env")
	opt := c.options(t)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				_ = RemoveEnvironment(prefix)
			}
		}
	}()
	var users sync.WaitGroup
	for range 4 {
		users.Add(1)
		go func() {
			defer users.Done()
			for range 5 {
				if err := Ensure(ctxT(t), prefix, lf, opt); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	users.Wait()
	close(stop)
	wg.Wait()
}

// Open reports a directory that vanishes as it is taken as ErrReplaced, which
// makes Ensure look again; and it does not look for ever.
func TestEnsureGivesUp(t *testing.T) {
	skipWithoutLock(t)
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc, where making a directory fails as if its parent were missing")
	}
	skipIfNoProc(t)
	c := newChannel(t)
	lf := c.lockfile(t, []string{"pip"}, cancelEnv(t, fakePython(t, tempDir(t), 0, "pip"))...)
	start := time.Now()
	err := Ensure(ctxT(t), "/proc/goomba-env", lf, c.options(t))
	if !errors.Is(err, envdir.ErrReplaced) {
		t.Errorf("err = %v after %v, want ErrReplaced", err, time.Since(start))
	}
}

func skipIfNoProc(t *testing.T) {
	t.Helper()
	if err := os.Mkdir("/proc/goomba-env", 0o755); !errors.Is(err, fs.ErrNotExist) {
		t.Skipf("mkdir in /proc: %v", err)
	}
}

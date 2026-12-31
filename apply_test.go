package goomba

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/richinsley/goomba/internal/staging"
	"github.com/richinsley/goomba/link"
)

// applyEnv installs an environment and publishes newer versions, all with
// archives: base 1 and lib 1 (needs base), extra 1, dir 1 -> dir 2 (drops a
// file), helper (needed by extra 2 only), and user files beside them.
type applyEnv struct {
	prefix string
	lock   LockOptions
	inst   InstallOptions
}

func newApplyEnv(t *testing.T) *applyEnv {
	t.Helper()
	if !staging.Supported {
		t.Skip("no directory exchange on this platform")
	}
	s := newSpecServer(t)
	ch := s.channel("ch")
	add := func(name, version string, depends []string, files ...tfile) {
		ch.add(t, buildPkg(t, tspec{name: name, version: version, build: "0", subdir: "noarch", noarch: "generic", depends: depends, files: files}))
	}
	const ph = "/opt/anaconda1anaconda2anaconda3"
	prefixed := func(p, text string) tfile {
		return tfile{path: p, data: text + " " + ph + "/share\n", placeholder: ph, fileMode: "text"}
	}
	add("base", "1.0", nil, tfile{path: "share/base", data: "base 1\n"}, tfile{path: "share/both/base", data: "1\n"})
	add("lib", "1.0", []string{"base"}, prefixed("share/lib", "lib 1"), tfile{path: "share/both/lib", data: "1\n"},
		tfile{path: "share/lib-old", data: "gone in 2\n"}, tfile{path: "share/lib-link", link: "lib"})
	add("extra", "1.0", nil, tfile{path: "share/extra", data: "extra 1\n"})
	plat := hostPlatform(t)
	ch.publishFull(t, plat)
	e := &applyEnv{
		prefix: filepath.Join(tempDir(t), "env"),
		lock:   s.lockOptions(t, []string{"lib", "extra"}, ch),
		inst:   InstallOptions{PkgsDir: filepath.Join(tempDir(t), "pkgs"), Client: s.client(), Virtual: testVirtual(t), Concurrency: 4},
	}
	_, err := Create(ctxT(t), e.prefix, e.lock, e.inst)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(e.prefix, "share", "both", "mine"), []byte("user file\n"), 0o600))
	must(t, os.Symlink(filepath.Join(e.prefix, "share", "both", "mine"), filepath.Join(e.prefix, "mine-link")))
	must(t, os.Mkdir(filepath.Join(e.prefix, "notes"), 0o700))
	add("base", "2.0", nil, tfile{path: "share/base", data: "base 2\n"}, tfile{path: "share/both/base", data: "2\n"})
	add("lib", "2.0", []string{"base >=2"}, prefixed("share/lib", "lib 2"), tfile{path: "share/both/lib", data: "2\n"},
		tfile{path: "share/lib-link", link: "lib"})
	add("extra", "2.0", []string{"helper"}, tfile{path: "share/extra", data: "extra 2\n"})
	add("helper", "1.0", nil, tfile{path: "share/helper", data: "helper\n"})
	add("clash", "1.0", nil, tfile{path: "share/extra", data: "clash\n"})
	add("grabby", "1.0", nil, tfile{path: "share/both/mine", data: "not yours\n"})
	ch.publishFull(t, plat)
	e.lock.Specs = nil
	return e
}

func (e *applyEnv) plan(t *testing.T, o UpdateOptions) *Change {
	t.Helper()
	o.Lock = e.lock
	c, err := PlanUpdate(ctxT(t), e.prefix, o)
	must(t, err)
	return c
}

// check fails unless the environment is finished, holds exactly dists, and
// nothing is left beside it.
func (e *applyEnv) check(t *testing.T, dists ...string) {
	t.Helper()
	must(t, CheckComplete(e.prefix))
	recs, err := link.ReadCondaMeta(e.prefix)
	must(t, err)
	got := []string{}
	for _, r := range recs {
		got = append(got, r.Record.Name+"-"+r.Record.Version)
		for _, p := range r.Paths {
			if _, err := os.Lstat(filepath.Join(e.prefix, p.Path)); err != nil {
				t.Errorf("%s: %v", r.Record.Dist(), err)
			}
		}
	}
	if !slices.Equal(got, dists) {
		t.Errorf("packages %q, want %q", got, dists)
	}
	ents, err := os.ReadDir(filepath.Dir(e.prefix))
	must(t, err)
	if len(ents) != 1 {
		t.Errorf("left beside the environment: %v", ents)
	}
	if b, err := os.ReadFile(filepath.Join(e.prefix, "mine-link")); err != nil || string(b) != "user file\n" {
		t.Errorf("user file: %q, %v", b, err)
	}
	if fi, err := os.Lstat(filepath.Join(e.prefix, "notes")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("user directory: %v, %v", fi, err)
	}
}

func (e *applyEnv) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.prefix, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyChange(t *testing.T) {
	e := newApplyEnv(t)
	apply := func(c *Change) {
		t.Helper()
		must(t, ApplyChange(ctxT(t), e.prefix, c, e.inst))
	}
	history := e.read(t, "conda-meta/history")

	apply(e.plan(t, UpdateOptions{Update: []string{"lib"}}))
	e.check(t, "base-2.0", "extra-1.0", "lib-2.0")
	resolved, err := filepath.EvalSymlinks(e.prefix)
	must(t, err)
	// The path written into the file is the environment's, not the stage's.
	if got, want := e.read(t, "share/lib"), "lib 2 "+resolved+"/share\n"; got != want {
		t.Errorf("share/lib: %q, want %q", got, want)
	}
	if got := e.read(t, "share/lib-old"); got != "" {
		t.Errorf("a file of the old version is still there: %q", got)
	}
	added, ok := strings.CutPrefix(e.read(t, "conda-meta/history"), history)
	if !ok {
		t.Fatal("the history was rewritten")
	}
	for _, want := range []string{"::lib-1.0-0", "::lib-2.0-0", "::base-1.0-0", "::base-2.0-0", `# update specs: ["lib"]`} {
		if !strings.Contains(added, want) {
			t.Errorf("history lacks %q:\n%s", want, added)
		}
	}

	apply(e.plan(t, UpdateOptions{Install: []string{"extra>=2"}}))
	e.check(t, "base-2.0", "extra-2.0", "helper-1.0", "lib-2.0")
	if got := readCondaMetaJSON(t, e.prefix, "extra-2.0-0")["requested_spec"]; got != "extra>=2" {
		t.Errorf("requested_spec %q", got)
	}

	// Asking for a package that is there only records the request.
	c := e.plan(t, UpdateOptions{Install: []string{"helper"}})
	if len(c.Steps) != 0 || c.Empty() {
		t.Errorf("steps %q, empty %v", stepText(c), c.Empty())
	}
	before := readCondaMetaJSON(t, e.prefix, "helper-1.0-0")
	apply(c)
	after := readCondaMetaJSON(t, e.prefix, "helper-1.0-0")
	if after["requested_spec"] != "helper" {
		t.Errorf("requested_spec %q", after["requested_spec"])
	}
	before["requested_spec"] = "helper"
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	if string(a) != string(b) {
		t.Errorf("the record changed:\n%s\n%s", a, b)
	}
	if c := e.plan(t, UpdateOptions{Install: []string{"helper"}}); !c.Empty() {
		t.Error("asking again: want an empty change")
	}

	c, err = PlanRemove(ctxT(t), e.prefix, []string{"extra", "lib", "helper"}, false)
	must(t, err)
	apply(c)
	e.check(t)

	// And an environment without packages can be filled again.
	apply(e.plan(t, UpdateOptions{Install: []string{"helper"}}))
	e.check(t, "helper-1.0")
}

// A dependency the new version no longer needs stays, unless Prune is set.
func TestApplyPrune(t *testing.T) {
	e := newApplyEnv(t)
	must(t, ApplyChange(ctxT(t), e.prefix, e.plan(t, UpdateOptions{Update: []string{"extra"}}), e.inst))
	e.check(t, "base-1.0", "extra-2.0", "helper-1.0", "lib-1.0")
	wantSteps(t, e.plan(t, UpdateOptions{Install: []string{"extra=1"}}), "~extra:requested")
	wantSteps(t, e.plan(t, UpdateOptions{Install: []string{"extra=1"}, Prune: true}), "~extra:requested", "-helper:no longer needed")
	// Pruned later, too.
	must(t, ApplyChange(ctxT(t), e.prefix, e.plan(t, UpdateOptions{Install: []string{"extra=1"}}), e.inst))
	wantSteps(t, e.plan(t, UpdateOptions{Install: []string{"extra=1"}}))
	wantSteps(t, e.plan(t, UpdateOptions{Install: []string{"extra=1"}, Prune: true}), "-helper:no longer needed")
}

// Every failure leaves the environment as it was, and nothing beside it.
func TestApplyChangeFails(t *testing.T) {
	e := newApplyEnv(t)
	before := treeOf(t, e.prefix)
	same := func(t *testing.T) {
		t.Helper()
		after := treeOf(t, e.prefix)
		if len(after) != len(before) {
			t.Errorf("%d entries, then %d", len(before), len(after))
		}
		for p, v := range before {
			if after[p] != v {
				t.Errorf("%s changed", p)
			}
		}
		e.check(t, "base-1.0", "extra-1.0", "lib-1.0")
	}
	update := e.plan(t, UpdateOptions{Update: []string{"lib"}})
	steps := []string{"fetched", "copied", "unlinked", "linked", "compiled", "recorded"}

	for _, name := range steps {
		t.Run("cancelled/"+name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctxT(t))
			defer cancel()
			err := applyChange(ctx, e.prefix, update, e.inst, func(s string) {
				if s == name {
					cancel()
				}
			})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("error %v", err)
			}
			same(t)
		})
	}
	t.Run("panic", func(t *testing.T) {
		opt := e.inst
		opt.Progress = func(ev Event) {
			if ev.Kind == EventLinked {
				panic("boom")
			}
		}
		func() {
			defer func() {
				if r := recover(); r != "boom" {
					t.Errorf("recovered %v", r)
				}
			}()
			_ = ApplyChange(ctxT(t), e.prefix, update, opt)
		}()
		same(t)
	})
	t.Run("two packages, one path", func(t *testing.T) {
		err := ApplyChange(ctxT(t), e.prefix, e.plan(t, UpdateOptions{Install: []string{"clash"}}), e.inst)
		if !errors.Is(err, ErrClobber) {
			t.Errorf("error %v", err)
		}
		same(t)
	})
	t.Run("a user's file in the way", func(t *testing.T) {
		err := ApplyChange(ctxT(t), e.prefix, e.plan(t, UpdateOptions{Install: []string{"grabby"}}), e.inst)
		if !errors.Is(err, link.ErrExists) {
			t.Errorf("error %v", err)
		}
		same(t)
	})
	t.Run("changed while preparing", func(t *testing.T) {
		p := filepath.Join(e.prefix, "share", "written-meanwhile")
		err := applyChange(ctxT(t), e.prefix, update, e.inst, func(s string) {
			if s == "linked" {
				must(t, os.WriteFile(p, []byte("x"), 0o644))
			}
		})
		if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "written-meanwhile") {
			t.Errorf("error %v", err)
		}
		must(t, os.Remove(p))
		same(t)
	})
	t.Run("locked meanwhile", func(t *testing.T) {
		ctx, cancel := context.WithCancel(ctxT(t))
		defer cancel()
		err := applyChange(ctx, e.prefix, update, e.inst, func(s string) {
			if s != "copied" {
				return
			}
			if err := CheckComplete(e.prefix); !errors.Is(err, ErrPrefixLocked) {
				t.Errorf("CheckComplete: %v", err)
			}
			if err := ApplyChange(ctxT(t), e.prefix, update, e.inst); !errors.Is(err, ErrPrefixLocked) {
				t.Errorf("a second change: %v", err)
			}
			if err := RemoveEnvironment(e.prefix); !errors.Is(err, ErrPrefixLocked) {
				t.Errorf("RemoveEnvironment: %v", err)
			}
			cancel()
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error %v", err)
		}
		same(t)
	})
	t.Run("not goomba's directory", func(t *testing.T) {
		dir := filepath.Join(filepath.Dir(e.prefix), staging.DirPrefix+"env")
		must(t, os.MkdirAll(filepath.Join(dir, "env"), 0o700))
		if err := ApplyChange(ctxT(t), e.prefix, update, e.inst); err == nil {
			t.Error("no error")
		}
		if _, err := os.Lstat(filepath.Join(dir, "env")); err != nil {
			t.Errorf("removed a directory goomba did not make: %v", err)
		}
		must(t, os.RemoveAll(dir))
		same(t)
	})
	t.Run("BeforeCommit", func(t *testing.T) {
		opt := e.inst
		opt.BeforeCommit = func(context.Context, string) error { return nil }
		if err := ApplyChange(ctxT(t), e.prefix, update, opt); !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("error %v", err)
		}
	})
	// Last: the plan is out of date once another change was made.
	extra := e.plan(t, UpdateOptions{Update: []string{"extra"}})
	must(t, ApplyChange(ctxT(t), e.prefix, update, e.inst))
	if err := ApplyChange(ctxT(t), e.prefix, extra, e.inst); !errors.Is(err, ErrChanged) {
		t.Errorf("an old plan: %v", err)
	}
	e.check(t, "base-2.0", "extra-1.0", "lib-2.0")
}

const applyKillArg = "goomba-apply-kill"

// TestApplyKillHelper is the helper process of TestApplyKilled: it makes an
// environment, says where, starts a change and kills itself at the step
// named.
func TestApplyKillHelper(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 || args[0] != applyKillArg {
		t.Skip("helper process of TestApplyKilled")
	}
	e := newApplyEnv(t)
	c := e.plan(t, UpdateOptions{Update: []string{"lib"}})
	fmt.Println("PREFIX", e.prefix)
	_ = applyChange(ctxT(t), e.prefix, c, e.inst, func(s string) {
		if s == args[1] {
			p, _ := os.FindProcess(os.Getpid())
			_ = p.Kill()
			select {}
		}
	})
	t.Fatal("not killed")
}

// TestApplyKilled kills a change at every step with SIGKILL: the environment
// must be wholly the old or wholly the new one, and the next change must
// work and leave nothing beside it.
func TestApplyKilled(t *testing.T) {
	if len(flag.Args()) > 0 {
		t.Skip("in a helper process")
	}
	if !staging.Supported {
		t.Skip("no directory exchange on this platform")
	}
	for _, name := range []string{"copied", "unlinked", "linked", "compiled", "recorded", "ready", "exchanged"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command(os.Args[0], "-test.run=^TestApplyKillHelper$", "--", applyKillArg, name)
			cmd.Env = append(os.Environ(), "TMPDIR="+tempDir(t))
			out, err := cmd.Output()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != -1 {
				t.Fatalf("helper was not killed: %v\n%s", err, out)
			}
			_, rest, _ := strings.Cut(string(out), "PREFIX ")
			prefix, _, _ := strings.Cut(rest, "\n")
			e := &applyEnv{prefix: prefix, inst: InstallOptions{PkgsDir: filepath.Join(tempDir(t), "pkgs")}}

			if _, err := os.Lstat(filepath.Join(filepath.Dir(prefix), staging.DirPrefix+"env")); err != nil {
				t.Errorf("the kill left nothing beside the environment: %v", err)
			}
			must(t, CheckComplete(prefix))
			want, dists := "1", []string{"base-1.0", "lib-1.0"}
			if name == "exchanged" {
				want, dists = "2", []string{"base-2.0", "lib-2.0"}
			}
			for f, text := range map[string]string{"share/base": "base " + want + "\n", "share/both/base": want + "\n", "share/both/lib": want + "\n"} {
				if got := e.read(t, f); got != text {
					t.Errorf("%s: %q, want %q", f, got, text)
				}
			}
			if got := e.read(t, "share/lib"); !strings.HasPrefix(got, "lib "+want+" ") {
				t.Errorf("share/lib: %q", got)
			}
			if old := e.read(t, "share/lib-old"); (old != "") != (want == "1") {
				t.Errorf("share/lib-old: %q", old)
			}
			c, err := PlanRemove(ctxT(t), prefix, []string{"extra"}, false)
			must(t, err)
			must(t, ApplyChange(ctxT(t), prefix, c, e.inst))
			e.check(t, dists...)
		})
	}
}

func TestRemoveEnvironment(t *testing.T) {
	e := newApplyEnv(t)
	outside := filepath.Join(tempDir(t), "outside")
	must(t, os.WriteFile(outside, []byte("x"), 0o644))
	must(t, os.Symlink(outside, filepath.Join(e.prefix, "out")))
	must(t, RemoveEnvironment(e.prefix))
	assertNoPrefix(t, e.prefix)
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("followed a symlink: %v", err)
	}
	if err := RemoveEnvironment(e.prefix); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing environment: %v", err)
	}
	other := filepath.Join(tempDir(t), "photos")
	must(t, os.MkdirAll(other, 0o755))
	must(t, os.WriteFile(filepath.Join(other, "a.jpg"), []byte("x"), 0o644))
	if err := RemoveEnvironment(other); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a directory that is no environment: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "a.jpg")); err != nil {
		t.Error(err)
	}
}

// Hard links must not let the change reach the old environment's files.
func TestLinkTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
	e := newApplyEnv(t)
	must(t, os.Chmod(filepath.Join(e.prefix, "notes"), 0o500))
	defer os.Chmod(filepath.Join(e.prefix, "notes"), 0o700)
	dst := filepath.Join(tempDir(t), "copy")
	must(t, staging.LinkTree(ctxT(t), e.prefix, dst))
	a, b := treeOf(t, e.prefix), treeOf(t, dst)
	if len(a) != len(b) {
		t.Errorf("%d entries, copy has %d", len(a), len(b))
	}
	for p, v := range a {
		if b[p] != v {
			t.Errorf("%s: %q, copy %q", p, v, b[p])
		}
	}
	x, err := os.Stat(filepath.Join(e.prefix, "conda-meta", "history"))
	must(t, err)
	y, err := os.Stat(filepath.Join(dst, "conda-meta", "history"))
	must(t, err)
	if os.SameFile(x, y) {
		t.Error("the history is shared, and it is appended to in place")
	}
	if !y.ModTime().Equal(x.ModTime()) || y.Mode() != x.Mode() {
		t.Error("the history's copy differs")
	}
}

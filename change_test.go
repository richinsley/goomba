package goomba

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/richinsley/goomba/internal/envdir"
	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/record"
)

// planState returns the planner's view of an environment of recs.
func planState(t *testing.T, specs []string, recs ...*record.PackageRecord) *envState {
	t.Helper()
	for _, r := range recs {
		r.Channel = "https://example.com/ch"
		r.URL = r.Channel + "/" + r.Subdir + "/" + r.Fn
	}
	lf, err := lock.FromRecords(hostPlatform(t), []string{"https://example.com/ch"}, specs, map[string]string{}, recs)
	must(t, err)
	in, err := newInstalled(lf)
	must(t, err)
	return in
}

// stepText renders steps as "<+|~|-><name>:<reason>".
func stepText(c *Change) []string {
	out := []string{}
	for _, s := range c.Steps {
		m := "~"
		if s.Old == nil {
			m = "+"
		} else if s.New == nil {
			m = "-"
		}
		out = append(out, m+s.Name()+":"+s.Reason.String())
	}
	return out
}

func wantSteps(t *testing.T, c *Change, want ...string) {
	t.Helper()
	if got := stepText(c); !slices.Equal(got, want) {
		t.Errorf("steps:\n got %q\nwant %q", got, want)
	}
}

func TestPlanRemove(t *testing.T) {
	s := &specChannel{recs: map[string][]*record.PackageRecord{}}
	env := func(specs ...string) *envState {
		return planState(t, specs,
			s.list("noarch", "app", "1", "0", "mid", "shared"),
			s.list("noarch", "mid", "1", "0", "leaf"),
			s.list("noarch", "leaf", "1", "0"),
			s.list("noarch", "shared", "1", "0"),
			s.list("noarch", "tool", "1", "0", "shared"),
			// A cycle, which the link order breaks by dropping an edge.
			s.list("noarch", "ring-a", "1", "0", "ring-b"),
			s.list("noarch", "ring-b", "1", "0", "ring-a", "leaf"),
		)
	}
	const (
		req, dep, orphan = ":requested", ":depends on a removed package", ":no longer needed"
	)
	for _, tc := range []struct {
		name    string
		specs   []string
		remove  []string
		cascade bool
		want    []string
		by      []string
		after   []string
	}{
		{name: "shared packages stay", specs: []string{"app", "tool"}, remove: []string{"app"},
			want: []string{"-app" + req, "-mid" + orphan}, after: []string{"tool"}},
		{name: "a requested dependency stays", specs: []string{"app", "tool", "mid"}, remove: []string{"app"},
			want: []string{"-app" + req}, after: []string{"mid", "tool"}},
		{name: "refused", specs: []string{"app", "tool"}, remove: []string{"mid"}, by: []string{"app"}},
		{name: "cascade", specs: []string{"app", "tool"}, remove: []string{"mid"}, cascade: true,
			want: []string{"-app" + dep, "-mid" + req}, after: []string{"tool"}},
		// No specs, as after an explicit install: top-level packages count.
		{name: "no specs", remove: []string{"shared"}, by: []string{"app", "tool"}},
		{name: "through a cycle", specs: []string{"ring-a"}, remove: []string{"leaf"}, by: []string{"app", "ring-a"}},
		{name: "a cycle goes whole", specs: []string{"app", "tool", "ring-a"}, remove: []string{"ring-a"},
			want: []string{"-ring-a" + req, "-ring-b" + dep}, after: []string{"app", "tool"}},
		{name: "case and duplicates", specs: []string{"app", "tool"}, remove: []string{"TOOL", "tool"},
			want: []string{"-tool" + req}, after: []string{"app"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := env(tc.specs...).planRemove(tc.remove, tc.cascade)
			if tc.by != nil {
				var re *RequiredError
				if !errors.As(err, &re) || !errors.Is(err, ErrRequired) || !slices.Equal(re.By, tc.by) {
					t.Fatalf("error %v, want required by %q", err, tc.by)
				}
				return
			}
			must(t, err)
			wantSteps(t, c, tc.want...)
			if !slices.Equal(c.After.Specs, tc.after) {
				t.Errorf("specs after: %q, want %q", c.After.Specs, tc.after)
			}
			if len(c.After.Packages)+len(c.Steps) != len(c.Before.Packages) {
				t.Errorf("%d packages after, %d removed, %d before", len(c.After.Packages), len(c.Steps), len(c.Before.Packages))
			}
		})
	}
	if _, err := env("app").planRemove([]string{"nosuch"}, true); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("unknown package: %v", err)
	}
}

// changeEnv installs base 1.0, lib 1.0 (needs base), extra 1.0 and a
// python: noarch package, then publishes newer versions of them.
func changeEnv(t *testing.T) (prefix string, opt LockOptions) {
	t.Helper()
	s := newSpecServer(t)
	ch := s.channel("ch")
	file := func(p string) []tfile { return []tfile{{path: p, data: p + "\n"}} }
	noarch := func(name, version string, depends ...string) {
		ch.add(t, buildPkg(t, tspec{name: name, version: version, build: "0", subdir: "noarch", noarch: "generic",
			depends: depends, files: file("share/" + name)}))
	}
	noarch("base", "1.0")
	noarch("lib", "1.0", "base")
	noarch("extra", "1.0")
	noarch("old-pin", "1.0")
	noarch("held", "1.0")
	noarch("holder", "1.0", "held <2")
	ch.add(t, fakePython(t, tempDir(t), 0))
	ch.add(t, buildPkg(t, tspec{name: "pure", version: "1.0", build: "0", subdir: "noarch", noarch: "python",
		depends: []string{"python"}, files: file("site-packages/pure.py")}))
	plat := hostPlatform(t)
	ch.publishFull(t, plat)
	opt = s.lockOptions(t, []string{"lib", "extra", "pure", "holder", "old-pin=1"}, ch)
	prefix = filepath.Join(tempDir(t), "env")
	_, err := Create(ctxT(t), prefix, opt, InstallOptions{PkgsDir: filepath.Join(tempDir(t), "pkgs"), Client: s.client()})
	must(t, err)

	ch.list("noarch", "base", "2.0", "0").Noarch = "generic"
	ch.list("noarch", "lib", "2.0", "0", "base >=2").Noarch = "generic"
	ch.list("noarch", "extra", "2.0", "0", "helper").Noarch = "generic"
	ch.list("noarch", "holder", "2.0", "0", "held >=2").Noarch = "generic"
	ch.list("noarch", "held", "2.0", "0").Noarch = "generic"
	ch.list("noarch", "helper", "1.0", "0").Noarch = "generic"
	ch.list(plat, "python", "3.12.1", "0_cpython")
	ch.publishFull(t, plat)
	opt.Specs = nil
	return prefix, opt
}

func TestPlanUpdate(t *testing.T) {
	prefix, lo := changeEnv(t)
	before := treeOf(t, prefix)
	const req, solved = ":requested", ":needed by the change"
	for _, tc := range []struct {
		name     string
		opt      UpdateOptions
		want     []string
		specs    []string
		affected []string
	}{
		{name: "one package leaves the rest", opt: UpdateOptions{Update: []string{"extra"}},
			want: []string{"~extra" + req, "+helper" + solved}, specs: []string{"extra", "holder", "lib", "old-pin=1", "pure"}},
		{name: "a dependency that must follow", opt: UpdateOptions{Update: []string{"lib"}},
			want: []string{"~base" + solved, "~lib" + req}, specs: []string{"extra", "holder", "lib", "old-pin=1", "pure"}},
		{name: "a dependency alone", opt: UpdateOptions{Update: []string{"base"}},
			want: []string{"~base" + req}, specs: []string{"extra", "holder", "lib", "old-pin=1", "pure"}, affected: []string{"lib"}},
		{name: "a package held back by another", opt: UpdateOptions{Update: []string{"held"}},
			want: []string{"~held" + req, "~holder" + solved}, specs: []string{"extra", "holder", "lib", "old-pin=1", "pure"}},
		{name: "installed and satisfied", opt: UpdateOptions{Install: []string{"extra"}},
			want: []string{}, specs: []string{"extra", "holder", "lib", "old-pin=1", "pure"}},
		{name: "a new spec", opt: UpdateOptions{Install: []string{"extra>=2"}},
			want: []string{"~extra" + req, "+helper" + solved}, specs: []string{"extra>=2", "holder", "lib", "old-pin=1", "pure"}},
		{name: "a name alone drops the old spec", opt: UpdateOptions{Install: []string{"old-pin"}},
			want: []string{}, specs: []string{"extra", "holder", "lib", "old-pin", "pure"}},
		{name: "a new package", opt: UpdateOptions{Install: []string{"helper"}},
			want: []string{"+helper" + req}, specs: []string{"extra", "helper", "holder", "lib", "old-pin=1", "pure"}},
		{name: "python moves site-packages", opt: UpdateOptions{Install: []string{"python=3.12"}},
			want: []string{"~pure:moves with python", "~python" + req}, specs: []string{"extra", "holder", "lib", "old-pin=1", "pure", "python=3.12"}},
		// Python stays on 3.11, though 3.12 is there.
		{name: "everything", opt: UpdateOptions{All: true},
			want:  []string{"~base" + solved, "~extra" + solved, "~held" + solved, "+helper" + solved, "~holder" + solved, "~lib" + solved},
			specs: []string{"extra", "holder", "lib", "old-pin=1", "pure"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.opt.Lock = lo
			c, err := PlanUpdate(ctxT(t), prefix, tc.opt)
			must(t, err)
			wantSteps(t, c, tc.want...)
			if !slices.Equal(c.After.Specs, tc.specs) {
				t.Errorf("specs after: %q, want %q", c.After.Specs, tc.specs)
			}
			if !slices.Equal(c.Affected, tc.affected) {
				t.Errorf("affected %q, want %q", c.Affected, tc.affected)
			}
			must(t, c.After.Validate())
		})
	}
	for _, tc := range []struct {
		name string
		opt  UpdateOptions
		want error
	}{
		{"nothing", UpdateOptions{}, ErrInvalidOptions},
		{"not installed", UpdateOptions{Update: []string{"helper"}}, ErrNotInstalled},
		{"twice", UpdateOptions{Update: []string{"lib"}, Install: []string{"lib>=2"}}, ErrInvalidOptions},
		{"pattern", UpdateOptions{Update: []string{"li*"}}, ErrInvalidOptions},
	} {
		tc.opt.Lock = lo
		if _, err := PlanUpdate(ctxT(t), prefix, tc.opt); !errors.Is(err, tc.want) {
			t.Errorf("%s: error %v, want %v", tc.name, err, tc.want)
		}
	}
	c, err := PlanRemove(ctxT(t), prefix, []string{"lib"}, false)
	must(t, err)
	wantSteps(t, c, "-base:no longer needed", "-lib"+req)

	after := treeOf(t, prefix)
	if len(after) != len(before) {
		t.Errorf("planning changed the prefix: %d entries, then %d", len(before), len(after))
	}
	for p, v := range before {
		if after[p] != v {
			t.Errorf("planning changed %s", p)
		}
	}
}

// A relative prefix works for a change as it does for InstallLock.
func TestChangeRelativePrefix(t *testing.T) {
	prefix, lo := changeEnv(t)
	t.Chdir(filepath.Dir(prefix))
	rel := "." + string(filepath.Separator) + filepath.Base(prefix)
	c, err := PlanUpdate(ctxT(t), rel, UpdateOptions{Lock: lo, Install: []string{"extra"}})
	must(t, err)
	if !c.Empty() {
		t.Errorf("PlanUpdate: steps %v, want none", stepText(c))
	}
	c, err = PlanRemove(ctxT(t), rel, []string{"extra"}, false)
	must(t, err)
	wantSteps(t, c, "-extra:requested")
	must(t, ApplyChange(ctxT(t), rel, c, InstallOptions{PkgsDir: filepath.Join(tempDir(t), "pkgs")}))
	if _, err := PlanRemove(ctxT(t), rel, []string{"extra"}, false); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("after the change: %v, want ErrNotInstalled", err)
	}
}

func TestPlanUnfinished(t *testing.T) {
	prefix, _ := changeEnv(t)
	must(t, os.WriteFile(filepath.Join(prefix, "conda-meta", envdir.Marker), nil, 0o644))
	if _, err := PlanRemove(ctxT(t), prefix, []string{"lib"}, false); !errors.Is(err, ErrIncomplete) {
		t.Errorf("error %v, want ErrIncomplete", err)
	}
	if _, err := PlanRemove(ctxT(t), filepath.Join(tempDir(t), "none"), []string{"lib"}, false); err == nil || !strings.Contains(err.Error(), "none") {
		t.Errorf("missing prefix: %v", err)
	}
}

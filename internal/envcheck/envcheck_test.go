package envcheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/richinsley/goomba/link"
)

func TestVerifySymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	root := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(root, "dir", "sub"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "file"), nil, 0o644))
	links := map[string]string{
		"ok": "file", "dir/up": "../file", "chain": "dir/up", "dirlink": "dir", "dir/sub/deep": "../../dir/../file",
		"dangling": "missing/x", "danglingdir/x": "",
	}
	delete(links, "danglingdir/x")
	for l, target := range links {
		must(t, os.Symlink(target, filepath.Join(root, l)))
	}
	must(t, Symlinks(context.Background(), root))
	for _, tc := range []struct{ link, target string }{
		{"esc", "../outside"},
		{"dir/esc", "../../x"},
		{"abs", "/etc/passwd"},
		{"dangling-esc", "missing/../../x"},
		{"viadir", "dirlink/../.."},
		{"loop1", "loop2"},
		{"empty", ""},
	} {
		t.Run(tc.link, func(t *testing.T) {
			p := filepath.Join(root, tc.link)
			if tc.target == "" {
				t.Skip("empty symlink targets cannot be created")
			}
			must(t, os.Symlink(tc.target, p))
			if tc.link == "loop1" {
				must(t, os.Symlink("loop1", filepath.Join(root, "loop2")))
				defer os.Remove(filepath.Join(root, "loop2"))
			}
			defer os.Remove(p)
			err := Symlinks(context.Background(), root)
			if !errors.Is(err, link.ErrUnsafePath) {
				t.Fatalf("err = %v, want ErrUnsafePath", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Symlinks(ctx, root); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled walk: %v", err)
	}
}

// TestVerifySymlinksSymlinkedPrefix (S4): a prefix path that is itself a
// symlink is walked.
func TestVerifySymlinksSymlinkedPrefix(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	must(t, os.MkdirAll(filepath.Join(real, "lib"), 0o755))
	must(t, os.Symlink("../../../../../../../../../../etc/passwd", filepath.Join(real, "lib", "escape")))
	alias := filepath.Join(root, "env")
	must(t, os.Symlink("real", alias))
	for _, p := range []string{real, alias} {
		if err := Symlinks(context.Background(), p); !errors.Is(err, link.ErrUnsafePath) {
			t.Errorf("Symlinks(%s) = %v, want ErrUnsafePath", filepath.Base(p), err)
		}
	}
}

func FuzzResolveInside(f *testing.F) {
	f.Add("file", "../file", "d", "x/../..")
	f.Add("../outside", "../../x", "/etc", "l1")
	f.Add("l2", "l1", "d/e/../../..", "missing/../../x")
	f.Fuzz(func(t *testing.T, t1, t2, t3, t4 string) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "d", "e"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		names := []string{"l1", "d/l2", "d/e/l3", "l4"}
		var made []string
		for i, target := range []string{t1, t2, t3, t4} {
			if target == "" || strings.ContainsRune(target, 0) || len(target) > 200 {
				continue
			}
			if os.Symlink(target, filepath.Join(root, filepath.FromSlash(names[i]))) == nil {
				made = append(made, names[i])
			}
		}
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range made {
			verdict := resolveInside(root, n)
			// Whatever the OS resolves the link to must be inside root
			// unless resolveInside refused it.
			if real, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(n))); err == nil && verdict == nil {
				if rel, err := filepath.Rel(realRoot, real); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					t.Fatalf("%s resolves to %s outside %s, accepted", n, real, realRoot)
				}
			}
		}
	})
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%v", err)
	}
}

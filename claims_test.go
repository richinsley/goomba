package goomba

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClaimsOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	prefix := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(prefix, "lib"), 0o755))
	must(t, os.WriteFile(filepath.Join(prefix, "lib", "x.so"), nil, 0o644))
	must(t, os.Symlink("lib", filepath.Join(prefix, "lib64")))
	c := claims{}
	dists := []string{"a-1-0", "b-1-0"}
	must(t, c.add(0, []dest{{"lib/x.so", claimFile}, {"Share/Doc", claimFile}}, dists))
	if got := c.owner(prefix, "lib/x.so", 1); got != 0 {
		t.Errorf("exact owner %d", got)
	}
	if got := c.owner(prefix, "lib64/x.so", 1); got != 0 {
		t.Errorf("owner through a symlink %d", got)
	}
	if got := c.owner(prefix, "share/doc", 1); got != 0 {
		t.Errorf("case-folded owner %d", got)
	}
	if got := c.owner(prefix, "lib/x.so", 0); got != -1 {
		t.Errorf("own path owned by %d", got)
	}
	if got := c.owner(prefix, "lib", 1); got != -1 {
		t.Errorf("implicit directory owned by %d", got)
	}
	ce := c.attributeExists(prefix, 1, []dest{{"lib", claimDir}, {"none", claimFile}, {"lib64/x.so", claimFile}}, dists)
	if ce == nil || ce.Path != "lib64/x.so" || ce.Packages != [2]string{"a-1-0", "b-1-0"} {
		t.Errorf("attributeExists = %+v", ce)
	}
}

func FuzzClaims(f *testing.F) {
	f.Add([]byte{0, 1, 1, 1, 0x80, 2})
	f.Add([]byte{0, 0, 1, 3, 2, 3, 0x81, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		paths := []string{"a", "a/b", "a/b/c", "d", "a/e", "d/f"}
		dists := []string{"x-1-0", "y-1-0", "z-1-0"}
		dests := make([][]dest, 3)
		for k := 0; k+1 < len(data) && k < 60; k += 2 {
			pkg := int(data[k]) % 3
			kind := claimFile
			if data[k+1]&0x80 != 0 {
				kind = claimDir
			}
			dests[pkg] = append(dests[pkg], dest{path: paths[int(data[k+1]&0x7f)%len(paths)], kind: kind})
		}
		c := claims{}
		for pkg := range dests {
			err := c.add(pkg, dests[pkg], dists)
			if err == nil {
				continue
			}
			var ce *ClobberError
			if !errors.As(err, &ce) || ce.Packages[0] == ce.Packages[1] || ce.Path == "" {
				t.Fatalf("add: %v", err)
			}
			return
		}
		// No conflict reported: no non-directory path is wanted by two
		// packages, and no package's file is a parent of another's path.
		for i := range dests {
			for j := range dests {
				if i == j {
					continue
				}
				for _, a := range dests[i] {
					for _, b := range dests[j] {
						if a.path == b.path && (a.kind != claimDir || b.kind != claimDir) {
							t.Fatalf("%s wanted by %s and %s", a.path, dists[i], dists[j])
						}
						if a.kind == claimFile && strings.HasPrefix(b.path, a.path+"/") {
							t.Fatalf("%s's file %s is a parent of %s's %s", dists[i], a.path, dists[j], b.path)
						}
					}
				}
			}
		}
	})
}

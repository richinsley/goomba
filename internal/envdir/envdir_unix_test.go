//go:build unix

package envdir

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestEmptyDirLarge (round 2 probe): the rollback's Empty removes
// everything, including a directory with thousands of entries (removed
// while being read), read-only directories, and symlinks to data outside
// (the links only).
func TestEmptyDirLarge(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "env")
	outside := filepath.Join(root, "outside")
	must(t, os.MkdirAll(filepath.Join(outside, "keep"), 0o755))
	must(t, os.WriteFile(filepath.Join(outside, "keep", "data"), []byte("x"), 0o644))
	big := filepath.Join(prefix, "lib", "big")
	must(t, os.MkdirAll(big, 0o755))
	for i := 0; i < 20000; i++ {
		must(t, os.WriteFile(filepath.Join(big, "f"+strconv.Itoa(i)+"-with-a-longer-name-to-fill-getdents-buffers"), nil, 0o644))
	}
	ro := filepath.Join(prefix, "share", "ro", "deeper")
	must(t, os.MkdirAll(ro, 0o755))
	must(t, os.WriteFile(filepath.Join(ro, "f"), nil, 0o444))
	must(t, os.Chmod(filepath.Join(prefix, "share", "ro"), 0o555))
	must(t, os.Symlink(filepath.Join(outside, "keep"), filepath.Join(prefix, "lib", "out")))
	d, err := LockDir(prefix)
	must(t, err)
	defer Unlock(d)
	if err := Empty(d); err != nil {
		t.Errorf("Empty: %v", err)
	}
	if ents, _ := os.ReadDir(prefix); len(ents) != 0 {
		var n []string
		for _, e := range ents {
			n = append(n, e.Name())
		}
		t.Errorf("left behind %v", n)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep", "data")); err != nil {
		t.Errorf("data outside removed: %v", err)
	}
}

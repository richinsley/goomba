package envdir

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/richinsley/goomba/record"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%v", err)
	}
}

// tempDir returns a private temporary directory whose path holds no
// symlink. macOS's TMPDIR lives under /var, itself a symlink to
// /private/var, and goomba resolves every path it installs to: tests that
// compared against the unresolved spelling t.TempDir() gives would check
// paths the code never uses.
func tempDir(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	must(t, err)
	return real
}

// sortedKeys returns m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func names(recs []*record.PackageRecord, idx []int) []string {
	var out []string
	for _, i := range idx {
		out = append(out, recs[i].Name)
	}
	return out
}

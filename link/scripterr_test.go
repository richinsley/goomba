package link

import (
	"errors"
	"path/filepath"
	"testing"
)

// TestLinkScriptError: Allowable is set exactly when naming the package in
// AllowScripts would let the entry in.
func TestLinkScriptError(t *testing.T) {
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"own script", "bin/.foo-post-link.sh", true},
		{"another package's script", "bin/.bar-post-link.sh", false},
		{"own name outside bin", "share/.foo-post-link.sh", false},
		{"nested in bin", "bin/sub/.foo-post-link.sh", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmp := t.TempDir()
			dir, rec := buildPkg(t, tmp, pkgSpec{name: "foo", files: []pkgFile{{path: c.path, data: "x"}}})
			opt := Options{Prefix: filepath.Join(tmp, "env"), Platform: "linux-64", Python: pythonInfo()}
			_, err := Link(t.Context(), dir, rec, opt)
			var e *LinkScriptError
			if !errors.As(err, &e) || !errors.Is(err, ErrLinkScript) {
				t.Fatalf("err = %v, want a *LinkScriptError", err)
			}
			if e.Package != "foo" || e.Path != c.path || e.Allowable != c.want {
				t.Errorf("got %+v, want path %s, allowable %v", *e, c.path, c.want)
			}
			opt.AllowScripts = []string{"foo"}
			if _, err := Link(t.Context(), dir, rec, opt); (err == nil) != c.want {
				t.Errorf("with the package allowed: %v, want success %v", err, c.want)
			}
		})
	}
}

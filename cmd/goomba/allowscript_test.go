package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/record"
	"github.com/richinsley/goomba/virtual"
)

// scriptPackage serves a package demo with one file, script, that would
// create a file next to itself if it were run, and returns a lockfile.
func scriptPackage(t *testing.T, script string) (string, *httptest.Server) {
	t.Helper()
	body := "#!/bin/sh\ntouch \"$PREFIX/ran\" \"$(dirname \"$0\")/ran\"\n"
	sum := sha256.Sum256([]byte(body))
	tarball := func(files map[string]string) []byte {
		var raw bytes.Buffer
		w := tar.NewWriter(&raw)
		for name, data := range files {
			if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			w.Write([]byte(data))
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		z, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		return z.EncodeAll(raw.Bytes(), nil)
	}
	const dist = "demo-1.0-h0_0"
	var pkg bytes.Buffer
	z := zip.NewWriter(&pkg)
	for _, f := range []struct {
		name string
		data []byte
	}{
		{"metadata.json", []byte(`{"conda_pkg_format_version": 2}`)},
		{"pkg-" + dist + ".tar.zst", tarball(map[string]string{script: body})},
		{"info-" + dist + ".tar.zst", tarball(map[string]string{
			"info/index.json": `{"name":"demo","version":"1.0","build":"h0_0","build_number":0,"subdir":"noarch","noarch":"generic","depends":[]}`,
			"info/paths.json": fmt.Sprintf(`{"paths_version":1,"paths":[{"_path":%q,"path_type":"hardlink","sha256":"%x","size_in_bytes":%d}]}`, script, sum, len(body)),
		})},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(f.data)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(pkg.Bytes()) }))
	t.Cleanup(srv.Close)
	plat := virtual.HostPlatform()
	if plat == "" {
		t.Skip("host has no conda platform")
	}
	h := sha256.Sum256(pkg.Bytes())
	lf, err := lock.FromRecords(plat, []string{srv.URL + "/ch"}, []string{"demo"}, map[string]string{}, []*record.PackageRecord{{
		Name: "demo", Version: "1.0", Build: "h0_0", Subdir: "noarch", Noarch: "generic",
		URL: srv.URL + "/ch/noarch/" + dist + ".conda", SHA256: hex.EncodeToString(h[:]), Size: int64(pkg.Len()),
	}})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := lf.Write(&buf); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "env.lock.json")
	if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return file, srv
}

// TestAllowScript: a package's link script is refused, with a hint naming
// the flag only where the flag helps; with the flag it is installed and
// not run.
func TestAllowScript(t *testing.T) {
	const own = "bin/.demo-post-link.sh"
	for _, c := range []struct {
		name, script string
		flags        []string
		code         int
		hint         bool
	}{
		{"refused", own, nil, exitFailure, true},
		{"other package allowed", own, []string{"--allow-script", "other"}, exitFailure, true},
		{"no wildcard", own, []string{"--allow-script", "*"}, exitFailure, true},
		{"allowed", own, []string{"--allow-script", "other", "--allow-script=demo"}, exitOK, false},
		{"another package's script", "bin/.other-post-link.sh", nil, exitFailure, false},
		{"another package's script, allowed", "bin/.other-post-link.sh", []string{"--allow-script", "demo", "--allow-script", "other"}, exitFailure, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			file, srv := scriptPackage(t, c.script)
			cache := t.TempDir()
			cl := &cli{
				client:   func() (*http.Client, error) { return srv.Client(), nil },
				cacheDir: func() (string, error) { return cache, nil },
			}
			prefix := filepath.Join(t.TempDir(), "env")
			code, _, stderr := runCLI(t, cl, append([]string{"create", "--lock", file, "-p", prefix}, c.flags...)...)
			if code != c.code {
				t.Fatalf("exit %d, want %d: %s", code, c.code, stderr)
			}
			if got := strings.Contains(stderr, "add --allow-script demo;"); got != c.hint {
				t.Errorf("hint shown = %v, want %v:\n%s", got, c.hint, stderr)
			}
			_, err := os.Stat(filepath.Join(prefix, filepath.FromSlash(c.script)))
			if installed := err == nil; installed != (c.code == exitOK) {
				t.Errorf("script installed = %v", installed)
			}
			for _, p := range []string{"ran", "bin/ran"} {
				if _, err := os.Lstat(filepath.Join(prefix, p)); err == nil {
					t.Errorf("the script was run: %s exists", p)
				}
			}
		})
	}
}

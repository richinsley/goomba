package goomba

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/richinsley/goomba/internal/envcheck"
	"github.com/richinsley/goomba/link"
)

// TestInstallNonNormalSymlinkTargets installs, through archive and link,
// packages shaped like conda-forge's ncurses-6.6-hdb14827_1, whose terminfo
// symlinks have targets such as ".././61/adm1178" (WP8c): the targets are
// written as shipped, the clobber check and the final symlink check accept
// them, and their digests are those of the files they reach, also from
// another package.
func TestInstallNonNormalSymlinkTargets(t *testing.T) {
	c := newChannel(t)
	ncurses := buildPkg(t, tspec{name: "ncurses", version: "6.6", build: "hdb14827_1", files: []tfile{
		{path: "share/terminfo/61/adm1178", data: "adm1178\n"},
		{path: "share/terminfo/31/1178", link: ".././61/adm1178"},
		{path: "share/terminfo/45/Eterm", link: ".././/61/./adm1178"},
		{path: "share/terminfo/E", link: "./45/"},
	}})
	user := buildPkg(t, tspec{name: "user", version: "1", build: "0", depends: []string{"ncurses"}, files: []tfile{
		{path: "lib/terminfo-1178", link: "./../share/terminfo/./31/1178"},
		{path: "lib/terminfo", link: "../share//terminfo/"},
	}})
	lf := c.lockfile(t, []string{"user"}, ncurses, user)
	prefix := filepath.Join(t.TempDir(), "env")
	must(t, InstallLock(context.Background(), prefix, lf, c.options(t)))

	want := sha256.Sum256([]byte("adm1178\n"))
	digest := hex.EncodeToString(want[:])
	for dist, links := range map[string]map[string]string{
		"ncurses-6.6-hdb14827_1": {"share/terminfo/31/1178": ".././61/adm1178", "share/terminfo/45/Eterm": ".././/61/./adm1178", "share/terminfo/E": "./45/"},
		"user-1-0":               {"lib/terminfo-1178": "./../share/terminfo/./31/1178", "lib/terminfo": "../share//terminfo/"},
	} {
		rec := readCondaMetaJSON(t, prefix, dist)
		paths := rec["paths_data"].(map[string]any)["paths"].([]any)
		for _, p := range paths {
			p := p.(map[string]any)
			rel := p["_path"].(string)
			target, ok := links[rel]
			if !ok {
				continue
			}
			if got, err := os.Readlink(filepath.Join(prefix, rel)); err != nil || got != target {
				t.Errorf("%s -> %q, %v; want %q", rel, got, err, target)
			}
			if p["path_type"] != "softlink" {
				t.Errorf("%s: path_type %v", rel, p["path_type"])
			}
			if rel == "share/terminfo/E" || rel == "lib/terminfo" {
				continue // directories: the empty digest
			}
			if p["sha256_in_prefix"] != digest {
				t.Errorf("%s: sha256_in_prefix %v, want %s", rel, p["sha256_in_prefix"], digest)
			}
		}
	}
	for _, rel := range []string{"lib/terminfo/E/Eterm", "lib/terminfo-1178"} {
		data, err := os.ReadFile(filepath.Join(prefix, rel))
		if err != nil || string(data) != "adm1178\n" {
			t.Errorf("%s: %q, %v", rel, data, err)
		}
	}
	if err := CheckComplete(prefix); err != nil {
		t.Errorf("CheckComplete: %v", err)
	}

	// ".." after a name stays refused, and nothing is left behind.
	bad := buildPkg(t, tspec{name: "bad", version: "1", build: "0", files: []tfile{
		{path: "share/x/l", link: "y/../../.."},
	}})
	prefix = filepath.Join(t.TempDir(), "bad")
	err := InstallLock(context.Background(), prefix, c.lockfile(t, nil, bad), c.options(t))
	if !errors.Is(err, link.ErrUnsafePath) {
		t.Fatalf("err = %v, want link.ErrUnsafePath", err)
	}
	assertNoPrefix(t, prefix)
}

// TestSymlinkDigestTrailingSlash (review of WP8c, N1): a symlink whose
// target ends in "/" or "/." after a file leads nowhere (ENOTDIR), so its
// sha256_in_prefix is the empty digest, as libmamba records; "./f" is the
// file's.
func TestSymlinkDigestTrailingSlash(t *testing.T) {
	c := newChannel(t)
	p := buildPkg(t, tspec{name: "p", version: "1", build: "0", files: []tfile{
		{path: "share/f", data: "data\n"},
		{path: "share/l1", link: "f/"},
		{path: "share/l2", link: "f/."},
		{path: "share/l3", link: "./f"},
		{path: "share/l4", link: "../share//f"},
		{path: "share/l5", link: "l3/"},
	}})
	prefix := filepath.Join(t.TempDir(), "env")
	must(t, InstallLock(context.Background(), prefix, c.lockfile(t, []string{"p"}, p), c.options(t)))
	sum := sha256.Sum256([]byte("data\n"))
	file := hex.EncodeToString(sum[:])
	want := map[string]string{"share/f": file, "share/l1": envcheck.EmptySHA256, "share/l2": envcheck.EmptySHA256, "share/l3": file, "share/l4": file, "share/l5": envcheck.EmptySHA256}
	rec := readCondaMetaJSON(t, prefix, "p-1-0")
	for _, x := range rec["paths_data"].(map[string]any)["paths"].([]any) {
		m := x.(map[string]any)
		rel := m["_path"].(string)
		if m["sha256_in_prefix"] != want[rel] {
			t.Errorf("%s: sha256_in_prefix %v, want %s", rel, m["sha256_in_prefix"], want[rel])
		}
		_, statErr := os.Stat(filepath.Join(prefix, rel))
		dead := want[rel] != file
		if rel == "share/l5" && runtime.GOOS == "darwin" && statErr == nil {
			// Older XNU flattens a trailing slash while walking a
			// symlink's target, so l5 -> "l3/" -> ./f resolves there
			// where Linux (and newer macOS) return ENOTDIR for the
			// intermediate slash. goomba records the Linux/libmamba
			// digest either way — asserted just above — so the kernel's
			// own verdict on this one link is the only thing that
			// varies across the platforms goomba ships on; accept it.
			continue
		}
		if (statErr == nil) == dead {
			t.Errorf("%s: stat %v", rel, statErr)
		}
	}
}

// symlinkDigest returns the sha256_in_prefix recorded for path in dist's
// conda-meta record.
func symlinkDigest(t *testing.T, prefix, dist, path string) string {
	t.Helper()
	meta := readCondaMetaJSON(t, prefix, dist)
	raw, _ := json.Marshal(meta["paths_data"])
	var pd struct {
		Paths []struct {
			Path   string `json:"_path"`
			Digest string `json:"sha256_in_prefix"`
		} `json:"paths"`
	}
	must(t, json.Unmarshal(raw, &pd))
	for _, e := range pd.Paths {
		if e.Path == path {
			return e.Digest
		}
	}
	t.Fatalf("%s has no %s", dist, path)
	return ""
}

// TestSymlinkDigestDeterministic (N6): a symlink into a package of the same
// layer, linked concurrently, and one into a package linked later (a
// broken dependency cycle) record the target's digest every time.
func TestSymlinkDigestDeterministic(t *testing.T) {
	c := newChannel(t)
	var files []tfile
	for i := 0; i < 300; i++ {
		files = append(files, tfile{path: "share/bulk/f" + strconv.Itoa(i), data: "bulk"})
	}
	target := "real library"
	sum := sha256.Sum256([]byte(target))
	want := hex.EncodeToString(sum[:])
	lf := c.lockfile(t, nil,
		buildPkg(t, tspec{name: "aaa-links", version: "1", build: "0", files: append(files[:150:150], tfile{path: "lib/libx.so", link: "libx.so.1"})}),
		buildPkg(t, tspec{name: "zzz-target", version: "1", build: "0", files: append(files[150:], tfile{path: "lib/libx.so.1", data: target})}),
	)
	for i := 0; i < 20; i++ {
		opt := c.options(t)
		opt.Concurrency = 2
		prefix := filepath.Join(t.TempDir(), "env")
		must(t, InstallLock(context.Background(), prefix, lf, opt))
		if got := symlinkDigest(t, prefix, "aaa-links-1-0", "lib/libx.so"); got != want {
			t.Fatalf("run %d: digest %s, want %s", i, got, want)
		}
	}

	// rattler's python test data cycle: _openmp_mutex's lib/libgomp.so.1
	// points to llvm-openmp's libomp.so, linked after it.
	libomp := "\x7fELF fake libomp\n"
	sum = sha256.Sum256([]byte(libomp))
	c2 := newChannel(t)
	lf2 := c2.lockfile(t, nil,
		buildPkg(t, tspec{name: "_openmp_mutex", version: "4.5", build: "1_llvm", depends: []string{"_libgcc_mutex 0.1 conda_forge", "llvm-openmp >=9.0.1"},
			files: []tfile{{path: "lib/libgomp.so.1", link: "libomp.so"}}}),
		buildPkg(t, tspec{name: "_libgcc_mutex", version: "0.1", build: "conda_forge", files: []tfile{{path: "share/mutex", data: "m"}}}),
		buildPkg(t, tspec{name: "llvm-openmp", version: "15.0.7", build: "h0cdce71_0", depends: []string{"libzlib >=1.2.13,<1.3.0a0"},
			files: []tfile{{path: "lib/libomp.so", data: libomp}}}),
		buildPkg(t, tspec{name: "libzlib", version: "1.2.13", build: "h166bdaf_4", depends: []string{"libgcc-ng >=12"},
			files: []tfile{{path: "lib/libz.so.1", data: "z"}}}),
		buildPkg(t, tspec{name: "libgcc-ng", version: "12.2.0", build: "h65d4601_19", depends: []string{"_libgcc_mutex 0.1 conda_forge", "_openmp_mutex >=4.5"},
			files: []tfile{{path: "lib/libgcc_s.so.1", data: "g"}}}),
	)
	prefix := filepath.Join(t.TempDir(), "env")
	must(t, InstallLock(context.Background(), prefix, lf2, c2.options(t)))
	if got := symlinkDigest(t, prefix, "_openmp_mutex-4.5-1_llvm", "lib/libgomp.so.1"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("symlink into a later package: digest %s", got)
	}
}

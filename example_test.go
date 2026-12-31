package goomba_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/solve"
)

// Create an environment with Python in it, straight from conda-forge.
func ExampleCreate() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}

	lf, err := goomba.Create(ctx, "py312",
		goomba.LockOptions{
			Specs:       []string{"python=3.12", "numpy>=2"},
			Channels:    []string{"conda-forge"},
			RepodataDir: filepath.Join(cache, "goomba", "repodata"),
		},
		goomba.InstallOptions{
			PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
			CompilePyc: true,
		})
	var unsolvable *solve.Unsolvable
	if errors.As(err, &unsolvable) {
		log.Fatal(unsolvable.Explanation) // says which specs conflict, and why
	}
	if err != nil {
		log.Fatal(err) // nothing was left behind
	}
	fmt.Println("installed", len(lf.Packages), "packages; run py312/bin/python")
}

// Install exactly the packages a lockfile names. This needs no solver and no
// channel index, and every archive must match the lockfile's sha256.
func ExampleInstallLock() {
	f, err := os.Open("env.lock.json")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	lf, err := lock.Read(f)
	if err != nil {
		log.Fatal(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	err = goomba.InstallLock(context.Background(), "env", lf, goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
	})
	if err != nil {
		log.Fatal(err)
	}
}

// Have a program's own Python ready each time it starts. The first run installs
// it; copies of the program that start meanwhile wait for that one.
func ExampleEnsure() {
	data, err := os.ReadFile("env.lock.json") // or from go:embed
	if err != nil {
		log.Fatal(err)
	}
	lf, err := lock.Read(bytes.NewReader(data))
	if err != nil {
		log.Fatal(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	prefix := filepath.Join(cache, "myprogram", fmt.Sprintf("%x", sha256.Sum256(data))[:16])
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	err = goomba.Ensure(ctx, prefix, lf, goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
	})
	if err != nil {
		log.Fatal(err)
	}
	out, err := exec.CommandContext(ctx, filepath.Join(prefix, "bin", "python"), "-I", "-c", "print(6*7)").Output()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(string(out))
}

// Add a package to an environment: look at the plan first, then carry it out.
func ExamplePlanUpdate() {
	ctx := context.Background()
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	plan, err := goomba.PlanUpdate(ctx, "py312", goomba.UpdateOptions{
		Install: []string{"pandas"},
		Lock: goomba.LockOptions{
			Channels:    []string{"conda-forge"},
			RepodataDir: filepath.Join(cache, "goomba", "repodata"),
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range plan.Steps {
		fmt.Println(s.Name(), s.Reason)
	}
	err = goomba.ApplyChange(ctx, "py312", plan, goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
	})
	if err != nil && !errors.Is(err, goomba.ErrOldNotRemoved) {
		log.Fatal(err) // the environment is as it was
	}
}

// Find out what a directory holds before using it.
func ExampleCheckComplete() {
	err := goomba.CheckComplete(filepath.Join(os.TempDir(), "goomba-example-no-such-env"))
	switch {
	case err == nil:
		fmt.Println("ready to use")
	case errors.Is(err, goomba.ErrPrefixLocked):
		fmt.Println("another process is installing it: wait")
	case errors.Is(err, goomba.ErrIncomplete):
		fmt.Println("an installation was killed: call RemoveIncomplete")
	case errors.Is(err, fs.ErrNotExist):
		fmt.Println("no environment: call InstallLock or Create")
	default:
		fmt.Println(err)
	}
	// Output: no environment: call InstallLock or Create
}

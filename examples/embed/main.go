// Command embed is a Go program that brings its own Python and numpy: one
// file to ship, which needs nothing installed on the machine it runs on.
//
// The binary holds a Python script and one lockfile per platform. The first
// run installs the environment the lockfile names, checking every package
// against its sha256. Later runs find it finished and start at once.
//
//	go run ./examples/embed 3 1 4 1 5 9 2 6
//
// The lockfiles were written by examples/lock. To make them again, with
// current packages:
//
//	go generate ./examples/embed
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/lock"
	"github.com/richinsley/goomba/virtual"
)

//go:generate go run github.com/richinsley/goomba/examples/lock ./locks python=3.12 numpy

//go:embed locks/*.lock.json
var locks embed.FS

//go:embed stats.py
var script string

func main() {
	var numbers []float64
	for _, arg := range os.Args[1:] {
		n, err := strconv.ParseFloat(arg, 64)
		if err != nil {
			log.Fatal(err)
		}
		numbers = append(numbers, n)
	}
	if len(numbers) == 0 {
		log.Fatal("usage: embed NUMBER...")
	}

	// The deadline covers the first run's downloads.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	python, err := setup(ctx)
	if err != nil {
		log.Fatal(err)
	}

	var stats struct{ Mean, Std, Median float64 }
	if err := call(ctx, python, script, numbers, &stats); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("mean %.3f, std %.3f, median %.3f\n", stats.Mean, stats.Std, stats.Median)
}

// setup makes sure this program's environment is installed, and returns the
// path of its Python.
func setup(ctx context.Context) (string, error) {
	data, err := locks.ReadFile("locks/" + virtual.HostPlatform() + ".lock.json")
	if err != nil {
		return "", fmt.Errorf("no environment for this platform: %w", err)
	}
	lf, err := lock.Read(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	// Naming the environment after its lockfile gives a new version of the
	// program, with other packages, an environment of its own.
	sum := sha256.Sum256(data)
	prefix := filepath.Join(cache, "goomba-embed-example", hex.EncodeToString(sum[:8]))
	err = ensure(ctx, prefix, lf, goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
	})
	return filepath.Join(prefix, "bin", "python"), err
}

// ensure returns once prefix holds a finished environment, installing lf
// there if it has to. Any number of processes may call it at once: one
// installs, and the others wait for it.
func ensure(ctx context.Context, prefix string, lf *lock.Lockfile, opt goomba.InstallOptions) error {
	for {
		err := goomba.CheckComplete(prefix)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = goomba.InstallLock(ctx, prefix, lf, opt)
		case errors.Is(err, goomba.ErrIncomplete):
			// An installation was killed. Clear it away and look again.
			err = goomba.RemoveIncomplete(prefix)
			if err == nil || errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		busy := errors.Is(err, goomba.ErrPrefixLocked) ||
			errors.Is(err, goomba.ErrPrefixNotEmpty) ||
			errors.Is(err, goomba.ErrNotIncomplete)
		if !busy {
			return err // nil: ready
		}
		// Another process is at work on it.
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ctx.Err(), err)
		case <-time.After(time.Second):
		}
	}
}

// call runs a Python script with in as JSON on its standard input, and
// decodes the JSON it prints into out.
func call(ctx context.Context, python, script string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	// -I keeps Python from reading PYTHON* variables and the user's own
	// site-packages.
	cmd := exec.CommandContext(ctx, python, "-I", "-c", script)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stderr = os.Stderr
	res, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("python: %w", err)
	}
	return json.Unmarshal(res, out)
}

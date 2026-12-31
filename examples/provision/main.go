// Command provision makes sure PREFIX holds the environment a lockfile
// describes, with pip packages added. PIP_SPECs are installed with pip inside
// goomba's transaction, so the environment counts as finished only once pip
// has succeeded.
//
// goomba.Ensure does the rest: it reuses a finished environment, waits while
// another process installs it, clears up after one that was killed, and
// refuses an environment that holds other conda packages than the lockfile
// names. It cannot see pip's packages, so give each set of those a prefix of
// its own.
//
// Make the lockfile with the CLI first; it must include pip if PIP_SPECs
// are given:
//
//	goomba lock -o env.lock.json python=3.12 pip
//	go run ./examples/provision env.lock.json ./env six==1.17.0
//
// The pip step assumes a Unix layout (bin/python).
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/lock"
)

func main() {
	if len(os.Args) < 3 {
		log.Fatal("usage: provision LOCKFILE PREFIX [PIP_SPEC...]")
	}
	lockFile, prefix, pipSpecs := os.Args[1], os.Args[2], os.Args[3:]

	f, err := os.Open(lockFile)
	if err != nil {
		log.Fatal(err)
	}
	lf, err := lock.Read(f) // strict: validates everything it returns
	f.Close()
	if err != nil {
		log.Fatal(err)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	opt := goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
		// The caller's last step, still inside the transaction.
		BeforeCommit: func(ctx context.Context, prefix string) error {
			return pipInstall(ctx, prefix, pipSpecs)
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if err := goomba.Ensure(ctx, prefix, lf, opt); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s is ready\n", prefix)
}

// pipInstall installs specs into the environment at prefix with its own pip.
// It runs inside the transaction: if it fails, or ctx ends, goomba rolls the
// whole environment back.
func pipInstall(ctx context.Context, prefix string, specs []string) error {
	if len(specs) == 0 {
		return nil
	}
	// -I and --isolated keep Python and pip from reading PYTHON* and PIP_*
	// variables, the user's site directory and the user's pip configuration;
	// PIP_CONFIG_FILE=/dev/null keeps pip from reading any configuration
	// file, the system's and the environment's too.
	args := append([]string{"-I", "-m", "pip", "install", "--isolated", "--no-input", "--disable-pip-version-check"}, specs...)
	cmd := exec.CommandContext(ctx, filepath.Join(prefix, "bin", "python"), args...)
	cmd.Env = append(os.Environ(), "PIP_CONFIG_FILE="+os.DevNull)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	// CommandContext kills pip when ctx ends, but not the processes pip
	// started; this hook must not return while they still run (see
	// failures.md).
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pip install: %w", err)
	}
	return nil
}

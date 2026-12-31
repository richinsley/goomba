// Command change adds packages to an environment that exists, or moves them
// to other versions, as "goomba install" does. It prints the plan, and carries
// it out only with -apply:
//
//	go run ./examples/change ./py312 'numpy>=2' pandas
//	go run ./examples/change -apply ./py312 'numpy>=2' pandas
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/solve"
)

func main() {
	apply := flag.Bool("apply", false, "carry the plan out")
	flag.Parse()
	if flag.NArg() < 2 {
		log.Fatal("usage: change [-apply] PREFIX SPEC...")
	}
	prefix, specs := flag.Arg(0), flag.Args()[1:]
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// Planning only reads the environment.
	plan, err := goomba.PlanUpdate(ctx, prefix, goomba.UpdateOptions{
		Install: specs,
		Lock: goomba.LockOptions{
			Channels:    []string{"conda-forge"},
			RepodataDir: filepath.Join(cache, "goomba", "repodata"),
		},
	})
	var unsolvable *solve.Unsolvable
	if errors.As(err, &unsolvable) {
		log.Fatalf("no solution:\n%s", unsolvable.Explanation)
	}
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range plan.Steps {
		switch {
		case s.Old == nil:
			fmt.Printf("add     %s %s (%s)\n", s.Name(), s.New.Version, s.Reason)
		case s.New == nil:
			fmt.Printf("remove  %s %s (%s)\n", s.Name(), s.Old.Version, s.Reason)
		default:
			fmt.Printf("replace %s %s with %s (%s)\n", s.Name(), s.Old.Version, s.New.Version, s.Reason)
		}
	}
	if plan.Empty() || !*apply {
		return
	}

	// The new environment is built beside the old one and takes its place in
	// one step: whatever happens here, prefix is wholly the old or the new.
	err = goomba.ApplyChange(ctx, prefix, plan, goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
	})
	switch {
	case errors.Is(err, goomba.ErrOldNotRemoved):
		log.Print(err) // the change was made; a directory was left beside it
	case errors.Is(err, goomba.ErrChanged):
		log.Fatal("something else changed the environment meanwhile: plan again")
	case err != nil:
		log.Fatal(err) // the environment is as it was
	}
	fmt.Printf("%s now holds %d packages\n", prefix, len(plan.After.Packages))
}

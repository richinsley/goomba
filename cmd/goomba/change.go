package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"text/tabwriter"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/lock"
)

// change runs the install, update and remove commands. They only plan so
// far: --dry-run is required.
func (c *cli) change(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	prefix := fs.String("p", "", "environment prefix")
	dryRun := fs.Bool("dry-run", false, "show what would change, and change nothing")
	var all, cascade *bool
	var nvidiaSMI *string
	var overrideFlags listFlag
	var rf *resolveFlags
	switch cmd {
	case "remove":
		cascade = fs.Bool("cascade", false, "also remove packages that depend on these, even ones you asked for")
	case "update":
		all = fs.Bool("all", false, "update every package")
		fallthrough
	default:
		nvidiaSMI = fs.String("nvidia-smi", "", "absolute path of nvidia-smi, to detect __cuda and __cuda_arch")
		fs.Var(&overrideFlags, "virtual-override", "NAME=VALUE: override a virtual package (repeatable; empty VALUE removes it)")
		rf = addResolveFlags(fs)
	}
	specs, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if err := checkRequired(fs, map[string]*string{"p": prefix}); err != nil {
		return err
	}
	if err := checkLineBreaks(fs, specs); err != nil {
		return err
	}
	everything := all != nil && *all
	switch {
	case !*dryRun:
		return fmt.Errorf("%w: %s: goomba cannot change an existing environment yet; --dry-run shows what would change", errUsage, cmd)
	case everything && len(specs) > 0:
		return fmt.Errorf("%w: %s: --all and package names are mutually exclusive", errUsage, cmd)
	case !everything && len(specs) == 0:
		return fmt.Errorf("%w: %s: name at least one package", errUsage, cmd)
	}
	abs, err := filepath.Abs(*prefix)
	if err != nil {
		return err
	}
	if cmd == "remove" {
		ch, err := goomba.PlanRemove(ctx, abs, specs, *cascade)
		if err != nil {
			return err
		}
		return c.printChange(ch)
	}

	if err := rf.check(cmd); err != nil {
		return err
	}
	overrides, err := c.overrides(overrideFlags)
	if err != nil {
		return err
	}
	if err := goomba.CheckComplete(abs); err != nil {
		return err
	}
	have, err := lock.FromPrefixContext(ctx, abs, "")
	if err != nil {
		return err
	}
	if len(rf.channels) == 0 {
		// conda-meta does not record the channels' priority.
		if len(have.Channels) != 1 {
			return fmt.Errorf("%w: %s: the environment uses %d channels; give them with -c, highest priority first", errUsage, cmd, len(have.Channels))
		}
		rf.channels = listFlag{have.Channels[0]}
	}
	ctx, cancel := context.WithTimeout(ctx, *rf.timeout)
	defer cancel()
	var client *http.Client
	if c.client != nil {
		if client, err = c.client(); err != nil {
			return err
		}
	}
	check := specs
	if everything {
		check = []string{have.Packages[0].Name}
	}
	lo, err := c.lockOptions(ctx, rf, check, "", overrides, *nvidiaSMI, client)
	if err != nil {
		return timedOut(err, *rf.timeout)
	}
	opt := goomba.UpdateOptions{Lock: lo, All: everything}
	if cmd == "update" {
		opt.Update = specs
	} else {
		opt.Install = specs
	}
	ch, err := goomba.PlanUpdate(ctx, abs, opt)
	if err != nil {
		return timedOut(err, *rf.timeout)
	}
	return c.printChange(ch)
}

// printChange writes a plan to standard output.
func (c *cli) printChange(ch *goomba.Change) error {
	if len(ch.Steps) == 0 {
		_, err := fmt.Fprintf(c.stdout, "nothing to change (%d packages)\n", len(ch.Before.Packages))
		return err
	}
	added, removed, replaced := 0, 0, 0
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	for _, s := range ch.Steps {
		mark, what := "~", ""
		switch {
		case s.Old == nil:
			mark, what = "+", s.New.Version+" "+s.New.Build
			added++
		case s.New == nil:
			mark, what = "-", s.Old.Version+" "+s.Old.Build
			removed++
		default:
			replaced++
			switch {
			case s.Reason == goomba.ReasonPython:
				what = s.Old.Version
			case s.Old.Version != s.New.Version:
				what = s.Old.Version + " -> " + s.New.Version
			default:
				what = s.Old.Version + " " + s.Old.Build + " -> " + s.New.Build
			}
		}
		fmt.Fprintf(tw, "%s %s\t%s\t%s\n", mark, cell(s.Name()), cell(what), s.Reason)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(c.stdout, "\n%d added, %d replaced, %d removed; %d packages -> %d\n", added, replaced, removed, len(ch.Before.Packages), len(ch.After.Packages))
	if err == nil && len(ch.Affected) > 0 {
		_, err = fmt.Fprintf(c.stdout, "%d unchanged packages depend on something that changes\n", len(ch.Affected))
	}
	if err == nil {
		_, err = fmt.Fprintln(c.stdout, "dry run: nothing was changed")
	}
	return err
}

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/link"
	"github.com/richinsley/goomba/solve"
)

// change runs the install, update and remove commands.
func (c *cli) change(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	t := addTarget(fs)
	addYes(fs)
	dryRun := fs.Bool("dry-run", false, "show what would change, and change nothing")
	pkgsDir := fs.String("pkgs-dir", "", "package cache (default: <user cache dir>/goomba/pkgs)")
	var all, cascade, prune *bool
	noPyc := new(bool)
	var allowScripts listFlag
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
		prune = fs.Bool("prune", false, "also remove packages nothing needs any more")
		fs.BoolVar(noPyc, "no-pyc", false, "do not byte-compile noarch: python packages")
		fs.Var(&allowScripts, "allow-script", "PACKAGE: install this package's own link script instead of refusing it; it is never run (repeatable)")
		nvidiaSMI = fs.String("nvidia-smi", "", "absolute path of nvidia-smi, to detect __cuda and __cuda_arch")
		fs.Var(&overrideFlags, "virtual-override", "NAME=VALUE: override a virtual package (repeatable; empty VALUE removes it)")
		rf = addResolveFlags(fs)
	}
	specs, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if err := checkLineBreaks(fs, specs); err != nil {
		return err
	}
	everything := all != nil && *all
	switch {
	case everything && len(specs) > 0:
		return fmt.Errorf("%w: %s: --all and package names are mutually exclusive", errUsage, cmd)
	case !everything && len(specs) == 0:
		return fmt.Errorf("%w: %s: name at least one package", errUsage, cmd)
	}
	abs, err := t.path(c, cmd, true)
	if err != nil {
		return err
	}
	if *pkgsDir, err = c.defaultDir(*pkgsDir, "pkgs", cmd, "--pkgs-dir"); err != nil {
		return err
	}
	inst := goomba.InstallOptions{
		PkgsDir:      *pkgsDir,
		CompilePyc:   !*noPyc,
		AllowScripts: allowScripts,
		Progress:     syncProgress(c.installProgress),
		Cmd:          "goomba " + cmd + " " + strings.Join(args, " "),
	}
	if cmd == "remove" {
		ch, err := goomba.PlanRemove(ctx, abs, specs, *cascade)
		if err != nil {
			return err
		}
		return c.carryOut(ctx, abs, ch, inst, *dryRun)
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
	have, err := prefixLock(ctx, abs)
	if err != nil {
		return err
	}
	if len(rf.channels) == 0 {
		// conda-meta does not record the channels' priority.
		if len(have.Channels) == 1 {
			rf.channels = listFlag{have.Channels[0]}
		} else if len(have.Channels) > 1 {
			return fmt.Errorf("%w: %s: the environment uses %d channels; give them with -c, highest priority first", errUsage, cmd, len(have.Channels))
		}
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
		if len(have.Packages) == 0 {
			return fmt.Errorf("%s has no packages to update", abs)
		}
		check = []string{have.Packages[0].Name}
	}
	lo, err := c.lockOptions(ctx, rf, check, "", overrides, *nvidiaSMI, client)
	if err != nil {
		return timedOut(err, *rf.timeout)
	}
	opt := goomba.UpdateOptions{Lock: lo, All: everything, Prune: *prune}
	if cmd == "update" {
		opt.Update = specs
	} else {
		opt.Install = specs
	}
	ch, err := goomba.PlanUpdate(ctx, abs, opt)
	if err != nil {
		var u *solve.Unsolvable
		if errors.As(err, &u) && len(have.Specs) > 0 {
			fmt.Fprintf(c.stderr, "goomba: the environment was asked for with: %s\n", terminalSafe(strings.Join(have.Specs, ", ")))
			fmt.Fprintln(c.stderr, "goomba: these still apply; \"goomba install\" with a new spec for a package replaces its old one. python keeps its minor version unless it is named.")
		}
		return timedOut(err, *rf.timeout)
	}
	inst.Client, inst.Virtual = client, lo.Virtual
	return timedOut(c.carryOut(ctx, abs, ch, inst, *dryRun), *rf.timeout)
}

// carryOut prints a plan and, unless dryRun is set, makes the change.
func (c *cli) carryOut(ctx context.Context, prefix string, ch *goomba.Change, opt goomba.InstallOptions, dryRun bool) error {
	if dryRun {
		return c.printChange(c.stdout, ch, true)
	}
	if err := c.printChange(c.stderr, ch, false); err != nil || ch.Empty() {
		return err
	}
	err := goomba.ApplyChange(ctx, prefix, ch, opt)
	if errors.Is(err, goomba.ErrOldNotRemoved) {
		fmt.Fprintf(c.stderr, "goomba: warning: %s\n", strings.TrimPrefix(message(err), "goomba: "))
		err = nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stderr, "changed %s (%d packages)\n", terminalSafe(prefix), len(ch.After.Packages))
	for _, s := range ch.Steps {
		if s.Name() == "python" && s.Old != nil && s.New != nil {
			c.warnLeftBehind(prefix, link.ShortPythonVersion(s.Old.Version), link.ShortPythonVersion(s.New.Version))
		}
	}
	return nil
}

// warnLeftBehind names the Python packages that something other than goomba,
// such as pip, installed for the python version old, which new does not see.
func (c *cli) warnLeftBehind(prefix, old, new string) {
	if old == new {
		return
	}
	dir := filepath.Join(prefix, "lib", "python"+old, "site-packages")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return // nothing was left there
	}
	var names []string
	for _, e := range ents {
		if d, ok := strings.CutSuffix(e.Name(), ".dist-info"); ok {
			name, _, _ := strings.Cut(d, "-")
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(c.stderr, "goomba: warning: python %s does not see these packages, which something else (pip?) installed for python %s in %s; install them again: %s\n",
			terminalSafe(new), terminalSafe(old), terminalSafe(dir), terminalSafe(strings.Join(names, ", ")))
	}
}

// printChange writes a plan to w.
func (c *cli) printChange(w io.Writer, ch *goomba.Change, dryRun bool) error {
	if ch.Empty() {
		_, err := fmt.Fprintf(w, "nothing to change (%d packages)\n", len(ch.Before.Packages))
		return err
	}
	if len(ch.Steps) == 0 {
		_, err := fmt.Fprintf(w, "no package changes; only what you asked for is recorded (%d packages)\n", len(ch.Before.Packages))
		return err
	}
	added, removed, replaced := 0, 0, 0
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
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
	_, err := fmt.Fprintf(w, "\n%d added, %d replaced, %d removed; %d packages -> %d\n", added, replaced, removed, len(ch.Before.Packages), len(ch.After.Packages))
	if err == nil && len(ch.Affected) > 0 {
		_, err = fmt.Fprintf(w, "%d unchanged packages depend on something that changes\n", len(ch.Affected))
	}
	if err == nil && dryRun {
		_, err = fmt.Fprintln(w, "dry run: nothing was changed")
	}
	return err
}

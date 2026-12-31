package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/richinsley/goomba"
)

// envPath returns PATH with bin of prefix first and the active
// environment's, and any other copy of prefix's own, taken out.
func (c *cli) envPath(prefix string) (string, error) {
	if strings.ContainsRune(prefix, filepath.ListSeparator) {
		return "", fmt.Errorf("%s contains %q, which cannot be in PATH", prefix, filepath.ListSeparator)
	}
	dirs := []string{}
	if prefix != "" {
		dirs = append(dirs, filepath.Join(prefix, "bin"))
	}
	drop := map[string]bool{}
	if prefix != "" {
		drop[filepath.Join(prefix, "bin")] = true
	}
	if old := c.getenv("CONDA_PREFIX"); old != "" {
		drop[filepath.Join(old, "bin")] = true
	}
	if path := c.getenv("PATH"); path != "" {
		for _, d := range filepath.SplitList(path) {
			if !drop[d] {
				dirs = append(dirs, d)
			}
		}
	}
	return strings.Join(dirs, string(filepath.ListSeparator)), nil
}

// runEnv returns the environment variables for a program run in prefix.
func (c *cli) runEnv(prefix string) ([]string, error) {
	path, err := c.envPath(prefix)
	if err != nil {
		return nil, err
	}
	set := []string{"PATH=" + path, "CONDA_PREFIX=" + prefix, "CONDA_DEFAULT_ENV=" + c.label(prefix), "CONDA_SHLVL=1"}
	var out []string
	if c.environ != nil {
		for _, kv := range c.environ() {
			k, _, _ := strings.Cut(kv, "=")
			switch k {
			case "PATH", "CONDA_PREFIX", "CONDA_DEFAULT_ENV", "CONDA_SHLVL":
			default:
				out = append(out, kv)
			}
		}
	}
	return append(out, set...), nil
}

// runCmd replaces goomba with a program run in an environment.
func (c *cli) runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	t := addTarget(fs)
	// The flags end at the program's name: what follows is the program's.
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: run: %v", errUsage, err)
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("%w: run: a program to run is required", errUsage)
	}
	prefix, err := t.path(c, "run", false)
	if err != nil {
		return err
	}
	if err := goomba.CheckComplete(prefix); err != nil {
		return err
	}
	env, err := c.runEnv(prefix)
	if err != nil {
		return err
	}
	path, err := c.envPath(prefix)
	if err != nil {
		return err
	}
	exe, err := lookPath(fs.Arg(0), path)
	if err != nil {
		return err
	}
	return c.exec(exe, fs.Args(), env)
}

// lookPath finds the program name in the directories of path. Unlike a
// shell it skips directories that are not absolute.
func lookPath(name, path string) (string, error) {
	executable := func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
	}
	if strings.ContainsRune(name, filepath.Separator) {
		if executable(name) {
			return name, nil
		}
		return "", fmt.Errorf("%s is not a program", name)
	}
	for _, d := range filepath.SplitList(path) {
		if p := filepath.Join(d, name); filepath.IsAbs(d) && executable(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: program not found in the environment or on PATH", name)
}

// shellQuote quotes s as one word of a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// scriptsVar records in the shell that activation ran the packages' scripts,
// so that deactivation does too.
const scriptsVar = "_GOOMBA_SCRIPTS"

// leave is shell code that undoes an activation but for PATH.
func (c *cli) leave() (string, error) {
	var b strings.Builder
	if old := c.getenv("CONDA_PREFIX"); old != "" && c.getenv(scriptsVar) != "" {
		scripts, err := activationScripts(old, "deactivate.d")
		if err != nil {
			return "", err
		}
		for i := len(scripts) - 1; i >= 0; i-- {
			fmt.Fprintf(&b, ". %s\n", shellQuote(scripts[i]))
		}
	}
	b.WriteString("if [ -n \"${_GOOMBA_PS1+x}\" ]; then PS1=\"$_GOOMBA_PS1\"; unset _GOOMBA_PS1; fi\n")
	b.WriteString("unset CONDA_PREFIX CONDA_DEFAULT_ENV CONDA_SHLVL CONDA_PROMPT_MODIFIER " + scriptsVar + "\n")
	return b.String(), nil
}

// activate prints shell code that puts an environment into use in the shell
// that evaluates it.
func (c *cli) activate(args []string) error {
	fs := flag.NewFlagSet("activate", flag.ContinueOnError)
	t := addTarget(fs)
	scripts := fs.Bool("run-scripts", false, "also run the activation scripts packages ship")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 || len(pos) == 1 && (*t.name != "" || *t.prefix != "") {
		return fmt.Errorf("%w: activate: name one environment", errUsage)
	}
	if len(pos) == 1 {
		if strings.ContainsRune(pos[0], filepath.Separator) {
			*t.prefix = pos[0]
		} else {
			*t.name = pos[0]
		}
	}
	prefix, err := t.path(c, "activate", false)
	if err != nil {
		return err
	}
	if err := goomba.CheckComplete(prefix); err != nil {
		return err
	}
	path, err := c.envPath(prefix)
	if err != nil {
		return err
	}
	out, err := c.leave()
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(out)
	name := c.label(prefix)
	fmt.Fprintf(&b, "export PATH=%s\n", shellQuote(path))
	fmt.Fprintf(&b, "export CONDA_PREFIX=%s\n", shellQuote(prefix))
	fmt.Fprintf(&b, "export CONDA_DEFAULT_ENV=%s\n", shellQuote(name))
	b.WriteString("export CONDA_SHLVL=1\n")
	// Shells expand what is in a prompt, so only a plain name goes there.
	if short := filepath.Base(name); envName.MatchString(short) {
		fmt.Fprintf(&b, "if [ -n \"${PS1+x}\" ]; then _GOOMBA_PS1=\"$PS1\"; PS1='(%s) '\"$PS1\"; fi\n", short)
	}
	files, err := activationScripts(prefix, "activate.d")
	if err != nil {
		return err
	}
	if *scripts && len(files) > 0 {
		b.WriteString("export " + scriptsVar + "=1\n")
		for _, f := range files {
			fmt.Fprintf(&b, ". %s\n", shellQuote(f))
		}
	} else if len(files) > 0 {
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = filepath.Base(f)
		}
		fmt.Fprintf(c.stderr, "goomba: not running %d activation scripts from packages (%s); --run-scripts runs them\n", len(files), terminalSafe(strings.Join(names, ", ")))
	}
	return c.shellCode(b.String(), "activate "+shellQuote(name))
}

// deactivate prints shell code that undoes activate.
func (c *cli) deactivate(args []string) error {
	if err := parse(flag.NewFlagSet("deactivate", flag.ContinueOnError), args, nil); err != nil {
		return err
	}
	path, err := c.envPath("")
	if err != nil {
		return err
	}
	out, err := c.leave()
	if err != nil {
		return err
	}
	return c.shellCode(out+fmt.Sprintf("export PATH=%s\n", shellQuote(path)), "deactivate")
}

// shellCode prints code for a shell to evaluate, and to a terminal how to.
func (c *cli) shellCode(code, cmd string) error {
	if c.stdoutTTY {
		fmt.Fprintf(c.stderr, "goomba: this only prints shell code. Run it with\n  eval \"$(goomba %s)\"\nor put this in your shell's startup file, and goomba activate works by itself:\n  eval \"$(goomba shell-hook)\"\n", cmd)
	}
	_, err := io.WriteString(c.stdout, code)
	return err
}

// shellHook prints a shell function that lets activate and deactivate change
// the shell they are typed in. It works in bash, zsh and other POSIX shells.
func (c *cli) shellHook(args []string) error {
	if err := parse(flag.NewFlagSet("shell-hook", flag.ContinueOnError), args, nil); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	q := shellQuote(exe)
	_, err = fmt.Fprintf(c.stdout, `goomba() {
  case "${1-}" in
    activate|deactivate)
      _goomba_code="$(%s "$@")" || { unset _goomba_code; return 1; }
      eval "$_goomba_code"
      unset _goomba_code
      ;;
    *) %s "$@" ;;
  esac
}
`, q, q)
	return err
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/richinsley/goomba"
	"github.com/richinsley/goomba/internal/rmtree"
	"github.com/richinsley/goomba/link"
	"github.com/richinsley/goomba/virtual"
)

// rootVar names the directory that holds named environments, in envs/.
const rootVar = "GOOMBA_ROOT"

// getenv returns the value of an environment variable, or "".
func (c *cli) getenv(name string) string {
	if c.environ == nil {
		return ""
	}
	v := ""
	for _, kv := range c.environ() {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

// root returns the root directory: $GOOMBA_ROOT, or ~/.goomba.
func (c *cli) root() (string, error) {
	if r := c.getenv(rootVar); r != "" {
		if !filepath.IsAbs(r) {
			return "", fmt.Errorf("%w: %s %q is not an absolute path", errUsage, rootVar, r)
		}
		return filepath.Clean(r), nil
	}
	if c.homeDir != nil {
		if h, err := c.homeDir(); err == nil && h != "" {
			return filepath.Join(h, ".goomba"), nil
		}
	}
	return "", fmt.Errorf("%w: no home directory; set %s, or use -p", errUsage, rootVar)
}

// envName is what -n accepts: one path component, safe in a shell prompt.
var envName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$`)

// target is an environment named on the command line.
type target struct{ name, prefix *string }

func addTarget(fs *flag.FlagSet) target {
	return target{
		name:   fs.String("n", "", "environment name, below the root directory's envs"),
		prefix: fs.String("p", "", "environment prefix"),
	}
}

// path returns the absolute prefix t stands for. With neither -n nor -p, it
// is the active environment's if active is set, and an error otherwise.
func (t target) path(c *cli, cmd string, active bool) (string, error) {
	switch {
	case *t.name != "" && *t.prefix != "":
		return "", fmt.Errorf("%w: %s: -n and -p are mutually exclusive", errUsage, cmd)
	case *t.name != "":
		return c.named(cmd, *t.name)
	case *t.prefix != "":
		return filepath.Abs(*t.prefix)
	case !active:
		return "", fmt.Errorf("%w: %s: -n NAME or -p PREFIX is required", errUsage, cmd)
	}
	p := c.getenv("CONDA_PREFIX")
	if p == "" {
		return "", fmt.Errorf("%w: %s: no environment is active; -n NAME or -p PREFIX is required", errUsage, cmd)
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%w: %s: CONDA_PREFIX %q is not an absolute path", errUsage, cmd, p)
	}
	fmt.Fprintf(c.stderr, "goomba: using the active environment, %s\n", terminalSafe(p))
	return filepath.Clean(p), nil
}

// named returns the prefix of the environment called name.
func (c *cli) named(cmd, name string) (string, error) {
	if !envName.MatchString(name) {
		return "", fmt.Errorf("%w: %s: %q is not an environment name (letters, digits, '_', '-' and '.'); use -p for a path", errUsage, cmd, name)
	}
	root, err := c.root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "envs", name), nil
}

// label is how messages and prompts name the environment at prefix: its name
// if it is a named one, else its path.
func (c *cli) label(prefix string) string {
	if root, err := c.root(); err == nil && filepath.Dir(prefix) == filepath.Join(root, "envs") {
		return filepath.Base(prefix)
	}
	return prefix
}

// addYes adds -y and --yes. The commands that take them do not ask, so the
// flags only spare callers used to conda an error.
func addYes(fs *flag.FlagSet) *bool {
	yes := fs.Bool("yes", false, "do not ask")
	fs.BoolVar(yes, "y", false, "do not ask")
	return yes
}

// env runs "env list" and "env remove".
func (c *cli) env(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: env: list or remove is required", errUsage)
	}
	switch args[0] {
	case "list":
		return c.envList(args[1:])
	case "remove":
		return c.envRemove(args[1:])
	case "-h", "-help", "--help":
		return flag.ErrHelp
	}
	return fmt.Errorf("%w: env: unknown command %q (list or remove)", errUsage, args[0])
}

func (c *cli) envList(args []string) error {
	if err := parse(flag.NewFlagSet("env list", flag.ContinueOnError), args, nil); err != nil {
		return err
	}
	root, err := c.root()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "envs")
	ents, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	active := c.getenv("CONDA_PREFIX")
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	n := 0
	for _, e := range ents {
		if !envName.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		state := ""
		switch err := goomba.CheckComplete(p); {
		case err == nil:
		case errors.Is(err, goomba.ErrIncomplete):
			state = "incomplete"
		case errors.Is(err, goomba.ErrPrefixLocked):
			state = "in use by goomba"
		case errors.Is(err, fs.ErrNotExist):
			continue
		default:
			state = "unusable"
		}
		mark := " "
		if p == active {
			mark = "*"
		}
		fmt.Fprintf(tw, "%s %s\t%s\t%s\n", mark, cell(e.Name()), cell(p), state)
		n++
	}
	if n == 0 {
		fmt.Fprintf(c.stderr, "no environments in %s\n", terminalSafe(dir))
	}
	return tw.Flush()
}

func (c *cli) envRemove(args []string) error {
	fs := flag.NewFlagSet("env remove", flag.ContinueOnError)
	t := addTarget(fs)
	yes := addYes(fs)
	if err := parse(fs, args, nil); err != nil {
		return err
	}
	prefix, err := t.path(c, "env remove", false)
	if err != nil {
		return err
	}
	state := goomba.CheckComplete(prefix)
	incomplete := errors.Is(state, goomba.ErrIncomplete)
	if state != nil && !incomplete {
		return state
	}
	if !*yes {
		return fmt.Errorf("%w: env remove: this deletes %s and everything in it, including files you put there; add --yes to do it", errUsage, prefix)
	}
	if incomplete {
		err = goomba.RemoveIncomplete(prefix)
	} else {
		err = goomba.RemoveEnvironment(prefix)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(c.stderr, "removed %s\n", terminalSafe(prefix))
	return nil
}

// info prints where goomba keeps things and what it takes this machine for.
func (c *cli) info(ctx context.Context, args []string) error {
	if err := parse(flag.NewFlagSet("info", flag.ContinueOnError), args, nil); err != nil {
		return err
	}
	overrides, err := c.overrides(nil)
	if err != nil {
		return err
	}
	platform := virtual.HostPlatform()
	detect := c.virtual
	if detect == nil {
		detect = virtual.Detect
	}
	virt, err := detect(ctx, virtual.Options{Platform: platform, Overrides: overrides})
	if err != nil {
		return fmt.Errorf("virtual packages: %w", err)
	}
	or := func(s string, err error) string {
		if err != nil || s == "" {
			return "none"
		}
		return s
	}
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(tw, "%s\t%s\n", k, cell(v)) }
	row("version", versionLine())
	row("platform", or(platform, nil))
	row("active environment", or(c.getenv("CONDA_PREFIX"), nil))
	row("root directory", or(c.root()))
	row("package cache", or(c.defaultDir("", "pkgs", "info", "--pkgs-dir")))
	row("index cache", or(c.defaultDir("", "repodata", "info", "--repodata-dir")))
	row("default channel", defaultChannel)
	for i, v := range virt {
		k := ""
		if i == 0 {
			k = "virtual packages"
		}
		row(k, strings.TrimSpace(v.Name+" "+v.Version+" "+v.Build))
	}
	return tw.Flush()
}

// search lists the packages of the channels that match a spec.
func (c *cli) search(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	platform := fs.String("platform", "", "platform to search for (default: this machine's)")
	rf := addResolveFlags(fs)
	specs, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(specs) != 1 {
		return fmt.Errorf("%w: search: one SPEC is required", errUsage)
	}
	if err := rf.check("search"); err != nil {
		return err
	}
	dir, err := c.defaultDir(*rf.repodataDir, "repodata", "search", "--repodata-dir")
	if err != nil {
		return err
	}
	channels := []string(rf.channels)
	if len(channels) == 0 {
		channels = []string{defaultChannel}
	}
	var client *http.Client
	if c.client != nil {
		if client, err = c.client(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, *rf.timeout)
	defer cancel()
	recs, err := goomba.Search(ctx, goomba.LockOptions{
		Specs: specs, Channels: channels, Platform: *platform, RepodataDir: dir,
		Client: client, Offline: *rf.offline, Progress: c.lockProgress(),
	})
	if err != nil {
		return timedOut(err, *rf.timeout)
	}
	if len(recs) == 0 {
		return fmt.Errorf("nothing matches %q in %s", specs[0], strings.Join(channels, ", "))
	}
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "Name\tVersion\tBuild\tChannel")
	for _, r := range recs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cell(r.Name), cell(r.Version), cell(r.Build), cell(channelName(r.Channel)))
	}
	return tw.Flush()
}

// clean removes goomba's default caches.
func (c *cli) clean(args []string) error {
	flags := flag.NewFlagSet("clean", flag.ContinueOnError)
	all := flags.Bool("all", false, "remove both caches")
	pkgs := flags.Bool("packages", false, "remove the package cache")
	index := flags.Bool("index", false, "remove the index cache")
	dryRun := flags.Bool("dry-run", false, "only show what would be removed")
	addYes(flags)
	if err := parse(flags, args, nil); err != nil {
		return err
	}
	var names []string
	if *all || *index {
		names = append(names, "repodata")
	}
	if *all || *pkgs {
		names = append(names, "pkgs")
	}
	if len(names) == 0 {
		return fmt.Errorf("%w: clean: --packages, --index or --all is required", errUsage)
	}
	for _, name := range names {
		dir, err := c.defaultDir("", name, "clean", "a user cache directory")
		if err != nil {
			return err
		}
		var files, size int64
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				fi, err := d.Info()
				if err != nil {
					return err
				}
				files, size = files+1, size+fi.Size()
			}
			return nil
		})
		switch {
		case errors.Is(err, fs.ErrNotExist) && files == 0:
			fmt.Fprintf(c.stderr, "%s: nothing to remove\n", terminalSafe(dir))
			continue
		case err != nil:
			return err
		}
		verb := "removed"
		if *dryRun {
			verb = "would remove"
		} else if err := rmtree.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove %s: %w", dir, err)
		}
		fmt.Fprintf(c.stderr, "%s %s (%d files, %.1f MB)\n", verb, terminalSafe(dir), files, float64(size)/1e6)
	}
	return nil
}

// listEntry is one package in "list --json".
type listEntry struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	Build         string `json:"build"`
	BuildNumber   uint64 `json:"build_number"`
	Channel       string `json:"channel"`
	Subdir        string `json:"subdir"`
	URL           string `json:"url"`
	SHA256        string `json:"sha256"`
	RequestedSpec string `json:"requested_spec"`
}

func (c *cli) listJSON(recs []*link.CondaMetaRecord) error {
	out := make([]listEntry, 0, len(recs))
	for _, r := range recs {
		out = append(out, listEntry{
			Name: r.Record.Name, Version: r.Record.Version, Build: r.Record.Build, BuildNumber: r.Record.BuildNumber,
			Channel: channelName(r.Record.Channel), Subdir: r.Record.Subdir, URL: r.Record.URL, SHA256: r.Record.SHA256,
			RequestedSpec: r.RequestedSpec,
		})
	}
	enc := json.NewEncoder(c.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// activationScripts lists the shell scripts packages put into the
// environment's etc/conda/<dir>, in the order conda runs them.
func activationScripts(prefix, dir string) ([]string, error) {
	d := filepath.Join(prefix, "etc", "conda", dir)
	ents, err := os.ReadDir(d)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".sh") {
			out = append(out, filepath.Join(d, e.Name()))
		}
	}
	slices.Sort(out)
	return out, nil
}

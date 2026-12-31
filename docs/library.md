# Using goomba from Go

```sh
go get github.com/richinsley/goomba
```

goomba needs Go 1.25 or later. The API reference is on
[pkg.go.dev](https://pkg.go.dev/github.com/richinsley/goomba). This page
shows how the pieces fit together. Every example here is a complete program
in [examples/](../examples).

| Example | Shows |
| --- | --- |
| [embed](../examples/embed/main.go) | a program that [carries its own Python](#ship-a-program-with-its-own-python) |
| [create](../examples/create/main.go) | [creating an environment](#create-an-environment-from-specs) from specs, with progress |
| [change](../examples/change/main.go) | [changing one](#change-an-environment): plan, then apply |
| [lock](../examples/lock/main.go) | [locking](#lock-at-development-time) for several platforms |
| [provision](../examples/provision/main.go) | [pip packages](#provision-with-pip-packages) inside the transaction |

Coding agents: [agents.md](agents.md) has the rules and the errors on one page.

## The API in brief

| Function | What it does |
| --- | --- |
| `Lock(ctx, LockOptions)` | Resolves match specs against channels into a `*lock.Lockfile`. Touches no prefix. |
| `InstallLock(ctx, prefix, lf, InstallOptions)` | Creates a new environment from a lockfile, as one transaction. |
| `Create(ctx, prefix, LockOptions, InstallOptions)` | `Lock`, then `InstallLock`. Returns the lockfile it installed. |
| `PlanUpdate(ctx, prefix, UpdateOptions)` | Works out what installing or updating packages would do. Only reads the environment. |
| `PlanRemove(ctx, prefix, names, cascade)` | The same for removing packages. Needs no channel. |
| `ApplyChange(ctx, prefix, change, InstallOptions)` | Carries a plan out, all or nothing. |
| `CheckComplete(prefix)` | Tells whether a prefix holds a finished environment, one being installed, or one a killed installation left behind. |
| `RemoveIncomplete(prefix)` | Removes what a killed installation left behind. |
| `RemoveEnvironment(prefix)` | Deletes a finished environment and everything in it. |
| `Search(ctx, LockOptions)` | Lists the versions of a package that match a spec. |
| `ValidateLock(LockOptions)`, `ValidateInstall(prefix, InstallOptions)` | Report the option and prefix errors `Lock` and `InstallLock` would return, without doing any work. |

Some things hold for the whole API:

- **No environment variables of its own.** The library reads no
  environment variables, no config files and nothing from the home
  directory. Every setting comes through `LockOptions` and
  `InstallOptions`, including the cache directories. Go's TLS stack still
  uses the system's trusted certificates, which `SSL_CERT_FILE` and
  `SSL_CERT_DIR` can change on Linux.
- **No proxy unless you pass one.** The default HTTP client uses no proxy.
  To use one, pass an `*http.Client` whose `Transport` sets `Proxy`.
- **Certificates come from the system.** Very small container images have none,
  and downloads then fail with `x509: certificate signed by unknown authority`.
  Install `ca-certificates` there.
- **Concurrency.** The API is safe to call from multiple goroutines. Calls
  for different prefixes run independently. On supported Unix platforms,
  installs and recovery for one prefix coordinate through its lock, and
  `CheckComplete` uses a brief shared lock for a nonempty prefix. Windows
  has no prefix lock and is not supported (see
  [compatibility.md](compatibility.md#platforms)).
- **Contexts.** Everything that solves, downloads or installs takes a
  `context.Context` and honors cancellation. `CheckComplete`,
  `RemoveIncomplete`, `RemoveEnvironment` and the validation functions have no
  context parameter and cannot be cancelled.

## Ship a program with its own Python

[examples/embed](../examples/embed/main.go) is a Go program that computes with
numpy on machines that have no Python. Its script and one lockfile per platform
are part of the binary:

```go
//go:generate go run github.com/richinsley/goomba/examples/lock ./locks python=3.12 numpy

//go:embed locks/*.lock.json
var locks embed.FS

//go:embed stats.py
var script string
```

The `go:generate` line works in any module that requires goomba. Run
`go generate` once to write the lockfiles for Linux and macOS, on x86-64 and
ARM64, and again whenever you want newer packages. Commit them, and
`stats.py`, beside the program. To try the example in goomba's own repository:

```sh
go run ./examples/embed 3 1 4 1 5 9 2 6
```

`setup` picks this machine's lockfile and names the environment after its hash.
That way a new version of the program, with other packages, gets an environment
of its own instead of finding the old one:

```go
	sum := sha256.Sum256(data)
	prefix := filepath.Join(cache, "goomba-embed-example", hex.EncodeToString(sum[:8]))
	err = ensure(ctx, prefix, lf, goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
	})
```

`ensure` is the part to copy. It installs the environment if it has to, waits
while another process does, and clears up after one that was killed:

```go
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
```

It treats a prefix that holds other files as one that is being installed, and
waits until the deadline. That is fine for a directory only this program uses.
If users choose the directory, take the
[longer loop](failures.md#a-retry-loop), which tells the two apart.

Python is then an ordinary program to run, at `<prefix>/bin/python`. `call` in
the example sends it JSON and reads JSON back.
[jumpboot](https://github.com/richinsley/jumpboot) builds more on the same
foundation: running Python processes that Go code can talk to.

## Create an environment from specs

[examples/create](../examples/create/main.go) does what
`goomba create -p PREFIX SPEC...` does:

```go
	lf, err := goomba.Create(ctx, prefix,
		goomba.LockOptions{
			Specs:       specs,
			Channels:    []string{"conda-forge"},
			RepodataDir: filepath.Join(cache, "goomba", "repodata"),
			Progress:    progress,
		},
		goomba.InstallOptions{
			PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
			CompilePyc: true,
			Progress:   progress,
		})

	var unsolvable *solve.Unsolvable
	switch {
	case errors.As(err, &unsolvable):
		fmt.Fprintf(os.Stderr, "no solution:\n%s\n", unsolvable.Explanation)
		os.Exit(1)
	case errors.Is(err, goomba.ErrPrefixNotEmpty):
		log.Fatalf("%s already exists; choose a new prefix", prefix)
	case err != nil:
		// The installation was rolled back (see docs/failures.md).
		log.Fatal(err)
	}
	fmt.Printf("created %s with %d packages\n", prefix, len(lf.Packages))
```

```sh
go run ./examples/create ./py312 python=3.12 pip
```

The options in this example:

- **Caches.** `RepodataDir` (channel indexes) and `PkgsDir` (package
  archives and their extracted trees) are required. They must be private
  to the user, and any number of processes can share them. The example
  uses the same directories as the CLI.
- **Defaults.** `Channels` lists channel names or https URLs, highest
  priority first. `Platform` defaults to this machine's, and `Virtual` to
  this machine's detected virtual packages.
- **Byte-compilation.** `CompilePyc` byte-compiles noarch python packages,
  as micromamba does by default. The zero value skips it.
- **The deadline.** `ctx` carries a deadline. Solving is NP-complete, and
  `Lock` imposes no limit of its own.

### Progress

`Progress` receives `Event`s. For `Lock` they arrive on the calling
goroutine. For `InstallLock` they may arrive concurrently from several
goroutines, so the example guards its output with a mutex:

```go
	// Progress may be called from several goroutines at once.
	var mu sync.Mutex
	progress := func(e goomba.Event) {
		mu.Lock()
		defer mu.Unlock()
		switch e.Kind {
		case goomba.EventSolved:
			fmt.Fprintf(os.Stderr, "solved: %d packages\n", e.Total)
		case goomba.EventLinked:
			fmt.Fprintf(os.Stderr, "linked %s (%d/%d)\n", e.Package, e.Done, e.Total)
		}
	}
```

The event kinds, in order:

- **Resolving:** `EventRepodata` (a channel's index is open), then
  `EventSolving` and `EventSolved`.
- **Installing:** `EventFetched` and `EventLinked` (once per package),
  `EventCompiling` and `EventCompiled`, `EventBeforeCommit`, then
  `EventDone`.

A panic in an install's `Progress` cancels the transaction, rolls it back
(unless it was reporting `EventDone`) and is raised again on the goroutine
that called `InstallLock`.

## Lock at development time

A lockfile fixes every package by URL and sha256, so it can be reviewed
before it ships, and installing it needs no solver.
[examples/lock](../examples/lock/main.go) writes one lockfile per platform:

```go
	for _, platform := range []string{"linux-64", "linux-aarch64", "osx-64", "osx-arm64"} {
		lf, err := goomba.Lock(ctx, goomba.LockOptions{
			Specs:       specs,
			Channels:    []string{"conda-forge"},
			Platform:    platform,
			Virtual:     virtual.Defaults(platform),
			RepodataDir: filepath.Join(cache, "goomba", "repodata"),
		})
```

```sh
go run ./examples/lock ./locks python=3.12 pip
```

The options in this example:

- **Other platforms need `Virtual`.** `Lock` will not guess another
  machine's virtual packages. `virtual.Defaults` gives conservative ones:
  glibc 2.28 and Linux 4.18 for Linux, macOS 13.0, and no GPU.
- **Stable output.** `lf.Write` writes canonical JSON, so the same solution
  gives the same bytes.
- **Bundles.** `lock.Bundle` holds one lockfile per platform in a single
  file.

## Change an environment

[examples/change](../examples/change/main.go) adds packages to an environment, or
moves them to other versions. Planning and applying are two steps, so a program
can show the plan, or have a person approve it, before anything happens:

```go
	// Planning only reads the environment.
	plan, err := goomba.PlanUpdate(ctx, prefix, goomba.UpdateOptions{
		Install: specs,
		Lock: goomba.LockOptions{
			Channels:    []string{"conda-forge"},
			RepodataDir: filepath.Join(cache, "goomba", "repodata"),
		},
	})
```

A program that asks its user can do both steps in one run: keep `plan`, and apply
it on a yes. If `prefix` holds no finished environment, `PlanUpdate` fails as
`CheckComplete` does.

`plan.Steps` lists each package that would be added, replaced or removed, with
the reason. `plan.After` is the lockfile of the result.

```go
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
```

```sh
go run ./examples/change ./py312 'numpy>=2' pandas          # the plan
go run ./examples/change -apply ./py312 'numpy>=2' pandas
```

- **`Install`** adds packages, or gives one you have a new spec. **`Update`**
  moves installed ones to the best version their spec allows, and **`All`** moves
  everything. Other packages stay as they are unless they have to move.
- **`PlanRemove`** plans a removal. It fails with a `*RequiredError` if a package
  that was asked for needs the one to remove.
- **`BeforeCommit` is not supported** by `ApplyChange`.

[transactions.md](transactions.md#changing-an-environment) says what is kept and
what it needs from the file system.

## Provision with pip packages

[examples/provision](../examples/provision/main.go) sets up an environment from a
lockfile given on the command line, and can add pip packages to it. It:

- reads a lockfile;
- reuses the environment if it is already there (without comparing it with
  the lockfile: give each lockfile its own prefix);
- recovers from a killed installation;
- waits while another process installs;
- otherwise installs, running pip inside goomba's transaction.

Reading the lockfile:

```go
	lf, err := lock.Read(f) // strict: validates everything it returns
```

`lock.Read` takes any `io.Reader`, so a lockfile embedded with `go:embed`
works the same way.

### The caller's step: BeforeCommit

```go
	opt := goomba.InstallOptions{
		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
		CompilePyc: true,
		// The caller's last step, still inside the transaction.
		BeforeCommit: func(ctx context.Context, prefix string) error {
			return pipInstall(ctx, prefix, pipSpecs)
		},
	}
```

```go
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
```

`BeforeCommit` runs after every package is linked, compiled and recorded,
and before goomba commits:

- **The environment is not finished yet.** It is locked, so callers that
  ask `CheckComplete` cannot use it until pip has succeeded.
- **Failure rolls back.** If pip fails, or the context ends, the whole
  environment is rolled back.

Killing pip does not kill the build processes it started; jumpboot runs pip
in its own process group for that reason. [failures.md](failures.md#pip-and-other-finishing-work)
lists what else a hook has to handle.

```sh
goomba lock -o env.lock.json python=3.12 pip
go run ./examples/provision env.lock.json ./env six==1.17.0
```

### Reuse and recovery

`ensure` in the same example loops over `CheckComplete` until the prefix
holds a finished environment:

| `CheckComplete` returns | `ensure` |
| --- | --- |
| `nil` | reuses the environment |
| `ErrPrefixLocked` | waits a second and looks again |
| `ErrIncomplete` | calls `RemoveIncomplete`, then looks again; another caller removing or reinstalling it first is fine |
| an error wrapping `fs.ErrNotExist` | calls `InstallLock`. On `ErrPrefixLocked` another installer won the race: it waits and looks again. On `ErrPrefixNotEmpty` it looks again, and returns the error if the prefix is a directory of other files. |
| anything else | returns the error |

The loop is printed in full in
[failures.md](failures.md#a-retry-loop).

## Other tasks

- **Report an environment's state.** `CheckComplete` answers, as in its
  [example](https://pkg.go.dev/github.com/richinsley/goomba#example-CheckComplete).
  Two answers can surprise: a prefix whose packages are still being downloaded
  reads as missing, because an installation takes the prefix only afterwards,
  and so does a directory that holds other files (`fs.ErrNotExist` means "no
  environment here").
- **List an environment.** `link.ReadCondaMeta(prefix)` returns its
  installed packages. It works on environments from goomba, micromamba or
  conda.
- **Lock an existing environment.** `lock.FromPrefixContext(ctx, prefix,
  platform)` does this without solving. Every package must have a sha256,
  so micromamba's explicit installs, which record none, are refused.
- **Remove an environment.** `RemoveEnvironment` deletes a finished one,
  `RemoveIncomplete` one whose installation was interrupted.
- **Search.** `Search` lists the versions of a package that match a spec.
- **Import @EXPLICIT.** `lock.ReadExplicit` reads conda's explicit files,
  and `Explicit.Resolve` turns one into a lockfile.
- **Export @EXPLICIT.** `(*lock.Lockfile).WriteExplicit` writes one.
- **Detect virtual packages yourself.** `virtual.Detect` does this, for
  example to show the user or to adjust them before calling `Lock` with
  `Virtual` set.

`link.ReadCondaMeta` and `lock.FromPrefixContext` need an absolute prefix, and
do not check that the environment is finished: call `CheckComplete` first. The CLI refuses
(`lock --from-prefix`) or warns (`list`) when the incomplete marker is
present.

## Errors

Branch on errors with `errors.Is` and `errors.As`; goomba wraps the errors
of the packages it builds on unchanged. The main ones are:

- **`*solve.Unsolvable`:** an explained conflict.
- **Prefix states:** `ErrPrefixNotEmpty`, `ErrPrefixLocked`,
  `ErrUnsafePrefix` and `ErrIncomplete`.
- **Recovery:** from `RemoveIncomplete`, `ErrNotIncomplete` (nothing to
  remove) and `ErrMountPoint` (something is mounted inside the prefix).
- **Changes:** `ErrChanged` (the environment is no longer what was planned for:
  plan again), `ErrOldNotRemoved` (the change was made, but a directory was left
  beside it), `ErrNotInstalled`, and `*RequiredError`.
- **Unsafe paths:** `*UnsafePathError`, found with `errors.As` behind
  `ErrUnsafePrefix` and the cache errors. Its `Path` names the directory
  another user could change.
- **The machine:** `*VirtualError` for unmet virtual packages, and
  `ErrPlatform` for a lockfile made for another platform.
- **Bad input:** `ErrInvalidOptions`.

[failures.md](failures.md) lists the errors callers branch on, with the
state each leaves and what to do.

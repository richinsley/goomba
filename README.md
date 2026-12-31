# goomba

**Conda environments from one small program, or from inside your own Go
program.** No Python, conda or micromamba needed, and no root.

```sh
curl -fsSL https://github.com/richinsley/goomba/releases/latest/download/install.sh | sh
```

```sh
goomba create -n demo python=3.12 pip       # make an environment
goomba install -n demo numpy pandas         # add to it
goomba run -n demo python script.py         # use it
goomba update -n demo --all                 # keep it fresh
```

- **It cannot leave an environment half changed.** `install`, `update` and
  `remove` build the new environment beside the old one and swap them in one
  step. Kill goomba at any moment and you have the old one or the new one.
- **It verifies everything.** Every package is checked against its sha256
  before it is unpacked. There is no switch to turn that off.
- **It does not run package scripts.** The only program it runs from an
  environment while installing is Python itself, to byte-compile.
- **It is quick.** Python 3.12 with pip takes about 8 seconds from nothing, and
  micromamba about 15 ([how that was measured](#speed)).
- **It is a Go library too.** Your program can [bring its own
  Python](#give-your-go-program-its-own-python): one file to ship, nothing to
  install first.

## Give your Go program its own Python

[examples/embed](examples/embed/main.go) is a Go program that computes with
numpy. The binary holds a Python script and lockfiles, and downloads the packages
they name. On a bare Debian with no Python, only `ca-certificates` added:

```console
$ ./embed 3 1 4 1 5 9 2 6       # first run, under 10 seconds: installs Python and numpy
mean 3.875, std 2.571, median 3.500
$ ./embed 1 2 3                 # from then on: 0.05 seconds
mean 2.000, std 0.816, median 2.000
```

To do the same in your program:

1. Choose the packages. This writes a lockfile for each platform:

   ```sh
   go get github.com/richinsley/goomba
   go run github.com/richinsley/goomba/examples/lock ./locks python=3.12 numpy
   ```

2. Embed `locks/` with `go:embed`.
3. Call `goomba.Ensure` when the program starts, as `setup` in the
   [example](examples/embed/main.go) does, and run the Python in it:

   ```go
   	err = goomba.Ensure(ctx, prefix, lf, goomba.InstallOptions{
   		PkgsDir:    filepath.Join(cache, "goomba", "pkgs"),
   		CompilePyc: true,
   	})
   ```

What you get:

- **One 12 MB file.** goomba is Go without cgo, so the program cross-compiles
  like any other, and there is no second executable to download and trust.
- **Your users get what you tested.** The lockfile names every package by URL and
  sha256. Nothing is solved on their machine, and a package that differs by one
  byte is refused.
- **Any conda package**, not only Python ones: numpy, PyTorch, ffmpeg,
  compilers.
- **It copes with real life.** Start four copies at once and one installs while
  the others wait. Kill it halfway and the next run clears up and starts again.
- **It keeps to itself.** The library reads no configuration files and no
  environment variables of its own, so a user's conda setup cannot change the
  result.

To let users choose the packages instead, one call finds and installs them:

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
```

| Start from | To |
| --- | --- |
| [examples/embed](examples/embed/main.go) | ship a program with its own Python |
| [examples/provision](examples/provision/main.go) | do that with pip packages too |
| [examples/create](examples/create/main.go) | create an environment from specs |
| [examples/change](examples/change/main.go) | add packages, after showing the plan |
| [examples/lock](examples/lock/main.go) | lock packages for every platform |

[docs/library.md](docs/library.md) explains them.
[jumpboot](https://github.com/richinsley/jumpboot) uses goomba this way.

**Working with a coding agent?** Point it at [docs/agents.md](docs/agents.md),
which has the recipes, the easy mistakes, and when not to use goomba.

## If you know conda

| You want to | goomba |
| --- | --- |
| create an environment | `goomba create -n demo python=3.12` |
| add, update, remove packages | `goomba install`, `update`, `remove` |
| see what would change first | the same, with `--dry-run` |
| run a program in it | `goomba run -n demo python` |
| activate it | `goomba activate demo`, after [one line in your shell's startup file](docs/cli.md#use-an-environment) |
| list environments, packages | `goomba env list`, `goomba list -n demo` |
| delete an environment | `goomba env remove -n demo --yes` |
| look for a package | `goomba search 'python=3.14'` |
| pin everything, and install exactly that elsewhere | `goomba lock -o demo.lock.json python=3.12`, then `goomba create -n demo --lock demo.lock.json` |

Packages come from conda-forge unless you say otherwise with `-c`. goomba
does not ask before it installs. It keeps other packages as they are, and
refuses to break one you asked for.

It works on environments micromamba made as well, if they record each
package's sha256 (all but those made from an explicit file).

[docs/cli.md](docs/cli.md) describes every command.

## Install

The script at the top puts one program into `~/.local/bin`, after checking it
against the sha256 the script was made with. It changes nothing else.
`GOOMBA_INSTALL_DIR` names another directory. If you would rather read it
first:

```sh
curl -fsSLO https://github.com/richinsley/goomba/releases/latest/download/install.sh
less install.sh
sh install.sh
```

You can also take an archive from the
[releases](https://github.com/richinsley/goomba/releases)
([how to verify it](docs/releasing.md#verify-a-release)), or build goomba with
Go 1.25 or later:

```sh
go install github.com/richinsley/goomba/cmd/goomba@latest
```

To remove goomba, delete the program, `~/.goomba` (your environments) and, with
`goomba clean --all` beforehand, its caches.

| System | |
| --- | --- |
| Linux, x86-64 | tested, including file-for-file comparisons with micromamba 2.2.0 |
| Linux, ARM64 | tested |
| macOS, Apple Silicon | tested; compared by hand with micromamba 2.2.0 |
| macOS, Intel | built, but never run |
| Windows | not supported |

## What it runs and depends on

Besides the new environment's own Python (to byte-compile), the library runs only
`nvidia-smi` and `getconf` from fixed system locations (or the `nvidia-smi` you
name) to detect the machine, and `/usr/bin/codesign` on Apple Silicon.

Besides the standard library, goomba is built from
`github.com/klauspost/compress` and `golang.org/x/sys`. Its tests also use
`github.com/vmihailenco/msgpack/v5`.

## What it does not do

- Run on Windows, or use channels that need a login.
- Read `environment.yml` or `.condarc` files.
- Install pip packages. Use `goomba run -n demo python -m pip install`.
- Run package scripts. The few packages that need one are refused unless you
  [allow them](docs/cli.md#packages-with-link-scripts), and activation scripts
  run only if you ask.

[docs/compatibility.md](docs/compatibility.md) lists exactly what is supported,
and where goomba differs from micromamba.

## Speed

`create python=3.12 pip` from conda-forge with empty caches, on a MacBook Pro
with an M5: three runs of each, alternating, took goomba 7.0, 7.7 and 8.7
seconds and micromamba 2.2.0 15.4, 15.5 and 15.8. That includes downloading the
packages, so your connection matters.

## Documentation

| Document | Contents |
| --- | --- |
| [docs/cli.md](docs/cli.md) | The `goomba` command |
| [docs/library.md](docs/library.md) | Using goomba from Go, with runnable examples |
| [docs/agents.md](docs/agents.md) | The same for coding agents: recipes, rules and errors on one page |
| [docs/compatibility.md](docs/compatibility.md) | Which part of conda goomba supports, and how it differs from micromamba |
| [docs/transactions.md](docs/transactions.md) | What an installation or a change guarantees, and where the guarantees stop |
| [docs/failures.md](docs/failures.md) | Errors, what stays locked, what rolls back, retrying, and pip |
| [docs/architecture.md](docs/architecture.md) | Packages, the resolver, the installer and the security model |
| [docs/releasing.md](docs/releasing.md) | How releases are made, and how to verify one |
| [CHANGELOG.md](CHANGELOG.md) | What changed |
| [pkg.go.dev](https://pkg.go.dev/github.com/richinsley/goomba) | API reference |

`AGENTS.md` and [docs/briefs](docs/briefs) record how goomba was built: the
rules every work package followed, and each package's brief.

## License

goomba is released under the MIT license; see [LICENSE](LICENSE). It
includes code ported from mamba, resolvo and rattler, under the BSD-3-Clause
license; see [NOTICE](NOTICE).

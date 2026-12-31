# goomba for coding agents

Read this if you write Go code that needs Python, or any other conda package,
and are deciding whether to use goomba or how to call it. It is short on
purpose. To work on goomba itself, read [AGENTS.md](../AGENTS.md) instead.

## Is goomba the right tool?

**Yes**, if a Go program has to:

- run Python code on machines that may have no Python;
- use packages with native parts (numpy, PyTorch, ffmpeg, compilers, CUDA
  libraries) that conda channels carry;
- install the same packages everywhere, checked by sha256;
- create or change conda environments without conda or micromamba.

**No**, if:

- it must run on Windows, which is not supported;
- the channel needs a login, which is not supported;
- packages from PyPI alone would do, and running a second program such as `uv`
  is fine;
- untrusted code must be contained. A goomba environment is a directory, not a
  sandbox.

## Pick a recipe

Each is a complete program. Copy it and change it.

| Task | Start from |
| --- | --- |
| Ship a Go program that brings its own Python | [examples/embed](../examples/embed/main.go) |
| The same, with pip packages too | [examples/provision](../examples/provision/main.go) |
| Create an environment from specs the user gives | [examples/create](../examples/create/main.go) |
| Add or update packages, showing the plan first | [examples/change](../examples/change/main.go) |
| Write lockfiles for several platforms | [examples/lock](../examples/lock/main.go) |

```sh
go get github.com/richinsley/goomba     # Go 1.25 or later, no cgo
```

If the packages are known when the program is written, use lockfiles: users then
get what you tested, and nothing is solved on their machine. This writes
`locks/<platform>.lock.json` for Linux and macOS, in any module that requires
goomba:

```sh
go run github.com/richinsley/goomba/examples/lock ./locks python=3.12 numpy
```

## Rules that are easy to get wrong

1. **Both cache directories are required**: `LockOptions.RepodataDir` and
   `InstallOptions.PkgsDir`. The library has no defaults, reads no environment
   variables and ignores `.condarc`. Use directories below `os.UserCacheDir()`.
2. **Channels are required too.** Pass `[]string{"conda-forge"}`. `defaults` is
   refused.
3. **Pass a context with a deadline** to `Lock`, `Create` and `PlanUpdate`.
   Solving has no time limit of its own.
4. **`Create` and `InstallLock` only make new environments.** The prefix must be
   missing or empty. To change one, use `PlanUpdate` or `PlanRemove`, then
   `ApplyChange`.
5. **Call `Ensure` each time the program starts.** It installs, reuses, waits for
   other processes and clears up after killed ones. Do not test whether the
   directory or `bin/python` exists: a half-made environment has those too.
6. **Name the prefix after the lockfile's hash.** `Ensure` refuses an environment
   with other packages (`ErrMismatch`) rather than change it.
7. **Without `Ensure`**, `ErrPrefixLocked` means another process is at work, so
   wait, and `ErrIncomplete` means `RemoveIncomplete`, then install again. Never
   delete the marker file.
8. **pip is not installed with Python.** Ask for `pip`, and run it in
   `BeforeCommit`, so that a failed pip install does not leave a finished
   environment.
9. **Run programs by path**: `<prefix>/bin/python`. Nothing needs activating.
   Pass `-I` to keep the user's `PYTHON*` variables and packages out.
10. **`Progress` is called from several goroutines at once.** Use a mutex.
11. **`Lock` for another platform needs `Virtual`**: pass
    `virtual.Defaults(platform)`.
12. **A proxy needs your own `Client`**: `HTTPS_PROXY` is not read.
13. **Small container images need CA certificates.** Without them downloads fail
    with `x509: certificate signed by unknown authority`: install
    `ca-certificates`.
14. **Do not retry an integrity error** (`*fetch.IntegrityError`) or work around
    it. The package is not the one that was locked.

## When a call fails

`link`, `solve` and `fetch` are packages below `github.com/richinsley/goomba/`.

| `errors.Is` / `errors.As` | Do this |
| --- | --- |
| `*solve.Unsolvable` | Show `Explanation`, which names the conflicting specs. Change the specs. |
| `goomba.ErrInvalidOptions` | Fix the call. The message names the option. |
| `goomba.ErrPrefixNotEmpty` | Use `CheckComplete` to see what is there. |
| `goomba.ErrMismatch` | The prefix belongs to another lockfile. Use one named after this lockfile's hash. |
| `goomba.ErrPrefixLocked`, `goomba.ErrIncomplete` | Use `Ensure`, or see rule 7. |
| `fs.ErrNotExist`, from `CheckComplete`, `PlanUpdate` or `PlanRemove` | There is no environment there: the prefix is missing, or holds other files, or its packages are still being downloaded. Create one. |
| `*fetch.IntegrityError` | Stop. Report it; do not retry. |
| `goomba.ErrChanged` | The environment changed since the plan. Plan again. |
| `goomba.ErrVirtual` | The machine is too old for a package, or has no GPU. Lock with other specs. |
| `link.ErrLinkScript` | The package has an install script, which goomba does not run. Ask the user before naming it in `AllowScripts`. |

After any of these the environment is as it was before the call.
[failures.md](failures.md) has the complete list.

## From the shell

Commands ask no questions. They exit 0 for success, 1 for a failure and 2 for
wrong usage. Results, a change's plan among them, go to standard output;
progress and errors go to standard error.

```sh
goomba create -n work python=3.12 numpy
goomba install -n work --dry-run pandas     # shows the plan, changes nothing
goomba install -n work pandas
goomba run -n work python script.py
goomba list -n work --json
goomba env remove -n work --yes             # deletes everything in it
```

## For your project's AGENTS.md

If your project uses goomba, this tells the next agent what it needs:

```markdown
Python comes from goomba (github.com/richinsley/goomba), not from the system.
Do not call `python`, `conda` or `micromamba` from PATH. To change the Python
packages, regenerate the lockfiles and commit them. Read
https://github.com/richinsley/goomba/blob/main/docs/agents.md before changing
code that calls goomba.
```

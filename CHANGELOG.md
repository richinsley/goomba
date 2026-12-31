# Changelog

## v0.3.0

A Go program can now bring its own Python with one call.

- New: `Ensure` makes sure that an environment holds a lockfile's packages. It
  reuses it, waits for another process that is installing it, clears up after one
  that was killed, or installs it. With it come `ErrMismatch` and `EventWaiting`.

- The source is easier to find your way in: what the transactions are built
  from moved from the root package to packages below `internal/`. Every import
  path, the API and all messages are unchanged.
- Two new examples: `examples/embed`, a Go program that brings its own Python,
  and `examples/change`, which plans and applies a change. `docs/agents.md` is a
  one-page guide for coding agents, and the API reference has examples.
- Fixed: `PlanUpdate` and `PlanRemove` refused a relative prefix, which the rest
  of the API accepts.

## v0.2.0

goomba is now a tool for everyday use, not only for creating environments.

### New commands

- **`install`, `update` and `remove`** change an existing environment. The new
  environment is built beside the old one and takes its place in one step, so
  a failure or a kill never leaves a mixture. `--dry-run` shows the plan.
- **Named environments**: `-n NAME`, `env list` and `env remove`. They live in
  `~/.goomba`, or `$GOOMBA_ROOT`.
- **`run`**, and **`activate`** and `deactivate` for bash, zsh and other POSIX
  shells.
- **`search`**, **`info`**, **`clean`**, **`version`** and `list --json`.
- **`create --allow-script PACKAGE`** installs a package that ships a link
  script, without running the script.

### An install script and binaries

Releases now hold programs for Linux and macOS, on x86-64 and ARM64, and an
`install.sh` that verifies what it downloads.

### Fixed

- Lockfiles accept packages whose version has an epoch, such as conda-forge's
  x264. Environments with ffmpeg could not be created before.
- A malformed channel index could crash goomba (GO-2026-6865, in
  `klauspost/compress`, now v1.20.5).
- An archive in the package cache that another of your own programs changed at
  the moment it was unpacked could be installed as changed. Every block is now
  checked as it is read.
- The test suite passes on macOS, and CI runs it there.

### For Go programs

- New: `PlanUpdate`, `PlanRemove` and `ApplyChange` with `Change`;
  `RemoveEnvironment`; `Search`; `link.LinkScriptError`,
  `link.Options.FinalPrefix` and `link.SetRequestedSpec`;
  `dag.Graph.AscendentsAcross`.
- Nothing was removed or renamed.
- goomba now needs Go 1.25.

## v0.1.0

The first release: `create`, `lock`, `export` and `list`, and the library
behind them.

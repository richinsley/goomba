# WP11: install into, update and remove from an existing environment

Read `AGENTS.md` first.

## Goal

Change a finished environment without ever leaving a broken one. goomba's
present promise is easy because a failed install can delete everything. Here
the environment already works and may hold files goomba did not install, so:

- an error, a cancellation or a kill leaves the old environment or the new
  one, complete, never a mixture;
- files no package owns (pip packages, notebooks, configuration) survive;
- `RemoveIncomplete` never deletes an environment because a change to it
  was interrupted.

## Part 1: the plan (done)

`PlanRemove` and `PlanUpdate` (`change.go`) return a `Change` and only read
the environment. The CLI shows it: `install`, `update` and `remove`, for now
with `--dry-run` required.

- **Removal needs no solver.** The packages that depend on the named ones,
  and those that nothing needs any more, are graph queries over dimensions 0
  and 1 of the install plan together. Dimension 0 alone would miss the edges
  moved aside to break cycles.
- **What an environment is kept for**: packages with a `requested_spec`,
  packages nothing depends on, and cycles nothing else needs. Removing
  something they need is refused unless `cascade` is set. (micromamba removes
  the dependents without asking.)
- **Others stay put.** The solve prefers every installed build. Because an
  installed package can hold a named one back (pandas 2.2.0 needs an old
  numpy), `update NAME` first solves without that preference to learn which
  version NAME should get, then solves again asking for that version.
- **Python keeps its minor version** unless it is named.
- **A moved site-packages directory** (a new Python minor version) makes every
  `noarch: python` package a step, though the package itself is the same.

## Part 2: the transaction (not started)

Build the new environment beside the old one, then exchange the two
directories in one system call.

1. Lock the prefix, check it is finished, and compute the plan again under the
   lock, so it cannot be out of date.
2. Fetch and verify every new archive.
3. Stage: make a copy of the prefix in a sibling directory, with a marker.
4. In the copy, unlink the old packages (dependents first), link the new ones
   by layer, check paths and symlinks, byte-compile, and write conda-meta and
   history.
5. Exchange the copy and the prefix. This is the commit.
6. Remove the old tree, now under the sibling name.

A kill before step 5 leaves the old environment untouched, and one after it
leaves the new one. Both leave a sibling directory to clean up, which its
marker identifies.

The alternative, changing files in place with a journal, was rejected: every
step would need its own recovery, and programs would see half-changed
environments meanwhile.

### Measured

A trial program outside the repository; 2,001 exchanges in a row while another
thread kept opening a file through the prefix path, which never failed.

| | Staging | Exchange |
| --- | --- | --- |
| macOS, APFS: 26,465 files | `clonefile` of the directory: 0.24–0.58 s; hard links: 6.7 s | `renamex_np(RENAME_SWAP)` works |
| Linux 6.8, ext4: 26,001 empty files | hard links: 0.10 s | `renameat2(RENAME_EXCHANGE)` works |
| Linux 6.8, container root | 0.11 s | works |
| Linux 6.8, tmpfs | 0.06 s | works |

A cloned tree had the same names, contents, modes and file times as the
original; directory times differ.

### To settle while building it

- **`link.Options.Prefix` has two meanings**: where files are written and the
  path written into them. They differ here and must become two options. This
  comes first.
- **Byte-compiling** runs the interpreter from the staged path. The compiled
  files must record the final path.
- **`BeforeCommit`** (jumpboot runs pip in it) would see the staged path, and
  pip would write that path into its scripts.
- **The lock** is held on the directory, so after the exchange it belongs to
  the old tree. Both directories must be locked, and a waiting process must
  check that it locked the one now at the path.
- **Hard links on Linux** mean a program that edits a file in place during the
  change edits both trees. Files created meanwhile exist only in the old one.
- **Refuse** a prefix with a mount point inside, a parent directory that
  cannot be written, and a file system without an exchange.
- **Clobber checks** must include files no package owns: a new package must
  not overwrite one.
- **pip packages** can depend on conda packages, and goomba does not see that.
  See the open question below.
- **Power loss** needs the staged tree synced before the exchange, since now
  there is something to lose.

### Tests

Kill at every step and check that the environment is wholly old or wholly new;
the same for a cancellation and a panic; user files survive; the Linux
file-for-file comparison with micromamba, extended to a changed environment.

## Open question

An update currently removes dependencies the new solution no longer needs, and
the plan lists them. micromamba 2.2.0's update leaves them. Keeping them is
safer when something installed with pip uses them; removing them gives the
environment a fresh solve would.

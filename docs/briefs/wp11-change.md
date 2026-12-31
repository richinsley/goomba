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
the environment. The CLI shows it with `--dry-run`.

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

## Part 2: the transaction (done)

`ApplyChange` (`apply.go`, `stage.go`). What it promises is in
`docs/transactions.md`.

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

### How it was settled

- **`link.Options.FinalPrefix`** is the path written into files, `Prefix` where
  they are created. The byte-compiler gets both too.
- **`BeforeCommit` is refused.** pip would write the staged path into its
  scripts.
- **The lock.** Both directories are locked, and whoever takes a lock checks
  that it is on the directory now at the path.
- **Changes by others** while the copy is made are found by comparing the
  environment before and after, and end the attempt. The history is copied, not
  linked, because it is appended to in place.
- **An installed package may share a path with another** (conda allows it).
  Removing or replacing one of them is refused, since that would delete the
  other's file.
- **Packages no longer needed** stay unless `Prune` is set: something installed
  with pip may use them.

### Not done

- The Linux file-for-file comparison with micromamba does not cover a changed
  environment yet.
- Digests in conda-meta of a symlink that belongs to an unchanged package, but
  points to a changed package's file, are not refreshed. conda does not
  either.

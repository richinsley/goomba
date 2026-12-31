# goomba test fixtures

- `pkgs/*.conda`: real conda-forge packages, copied unchanged from the
  package cache of a micromamba 2.2.0 environment created with
  `micromamba create -n base-3.11 -c conda-forge python=3.11`
  (`$GOOMBA_REF_ROOT/pkgs`), also downloadable from
  `https://conda.anaconda.org/conda-forge/<subdir>/<file>`. Their licenses
  are recorded in each archive's `info/index.json`.
- `clobber/*`: rattler's clobbering test packages (BSD-3-Clause), copied
  unchanged from `$GOOMBA_REFS/rattler/test-data/clobber/`.

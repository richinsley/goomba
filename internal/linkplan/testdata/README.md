# linkplan test fixtures

- `topological-sort/*.json`: rattler's topological sort test data
  (BSD-3-Clause). `big_resolution.json` is copied verbatim from
  `$GOOMBA_REFS/rattler/test-data/topological-sort/`; the other files are
  the JSON literals of the test functions in
  `$GOOMBA_REFS/rattler/crates/rattler_conda_types/src/repo_data/topological_sort.rs`
  (`get_resolved_packages_for_python`, `_numpy`, `_two_roots`,
  `_rootless_graph`, `_python_pip` (python plus its pip literal) and
  `get_packages_with_disconnected_cycle`), reformatted.
